package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// A Mafia game is saved as two files.
//
//	<id>.json         the game state: everything needed to resume and to score
//	<id>.calls.jsonl  one JSON object per model request, appended and never rewritten
//
// The state lists every call in short form with the position of its full record
// in the log, so a single prompt can be read without scanning the log.
const mafiaFormat = 2

type callSummary struct {
	ID         string         `json:"id"`
	Action     action         `json:"action"`
	Provider   string         `json:"provider"`
	Model      string         `json:"model"`
	Started    time.Time      `json:"started"`
	DurationMS int64          `json:"durationMs"`
	Status     string         `json:"status"`
	Error      string         `json:"error,omitempty"`
	Fallback   string         `json:"fallback,omitempty"`
	Retries    int            `json:"retries,omitempty"`
	Usage      map[string]any `json:"usage,omitempty"`
	Batch      string         `json:"batch,omitempty"` // the OpenRouter batch that answered it
	Offset     int64          `json:"offset"`
	Length     int64          `json:"length"`
}

type callLog struct {
	path  string
	ready bool
	size  int64
	err   error // the first write failure; it stops the next checkpoint
}

// prepare checks the log against the saved state before the first append. Calls
// written after the last checkpoint stay in the log. It returns how many there
// are so their IDs are not used again. A half-written last line is removed.
func (l *callLog) prepare(expected int64) (int, error) {
	if l.ready {
		return 0, nil
	}
	file, err := os.OpenFile(l.path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() < expected {
		return 0, fmt.Errorf("call log %s is shorter than the saved game expects", l.path)
	}
	tail := make([]byte, info.Size()-expected)
	if _, err = file.ReadAt(tail, expected); err != nil && err != io.EOF {
		return 0, err
	}
	complete := bytes.LastIndexByte(tail, '\n') + 1
	if complete < len(tail) {
		if err = file.Truncate(expected + int64(complete)); err != nil {
			return 0, err
		}
	}
	l.size, l.ready = expected+int64(complete), true
	return bytes.Count(tail[:complete], []byte{'\n'}), nil
}

// append writes one record and returns where it starts.
func (l *callLog) append(record []byte) (int64, error) {
	if l.err != nil {
		return 0, l.err
	}
	file, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err == nil {
		_, err = file.Write(append(record, '\n'))
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		l.err = fmt.Errorf("could not write the call log: %w", err)
		return 0, l.err
	}
	offset := l.size
	l.size += int64(len(record)) + 1
	return offset, nil
}

// sync makes the appended records durable. A checkpoint that mentions a call is
// saved only after this succeeds.
func (l *callLog) sync() error {
	if l.err != nil || !l.ready {
		return l.err
	}
	file, err := os.OpenFile(l.path, os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

// readCall returns one full call record from a log.
func readCall(path string, offset, length int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	record := make([]byte, length)
	if _, err = file.ReadAt(record, offset); err != nil {
		return nil, err
	}
	return record, nil
}

func (g *game) lock() {
	if g.mu == nil {
		g.mu = new(sync.Mutex)
	}
	g.mu.Lock()
}
func (g *game) unlock() { g.mu.Unlock() }

// openLog readies the call log before a request is numbered.
func (g *game) openLog() error {
	if g.log == nil || g.log.ready {
		return nil
	}
	end := int64(0)
	for _, call := range g.Calls {
		end = max(end, call.Offset+call.Length+1)
	}
	unsaved, err := g.log.prepare(end)
	if err != nil {
		return err
	}
	g.CallCount += unsaved
	// A game saved before the log existed carries its calls inline. Move them.
	inline := g.Traces
	g.Traces = nil
	for _, t := range inline {
		g.record(t)
	}
	return g.log.err
}

// record keeps a finished request. With a log attached, the full record goes to
// the log and the state keeps the short form.
func (g *game) record(t trace) {
	if g.log == nil {
		g.Traces = append(g.Traces, t)
		return
	}
	line, err := json.Marshal(t)
	if err != nil {
		g.log.err = err
		return
	}
	offset, err := g.log.append(line)
	if err != nil {
		return
	}
	model := t.ResolvedModel
	if model == "" {
		model = t.Connection.Model
	}
	g.Calls = append(g.Calls, callSummary{ID: t.ID, Action: t.Action, Provider: t.Connection.Provider, Model: model,
		Started: t.Started, DurationMS: t.DurationMS, Status: t.Status, Error: t.Error, Fallback: t.Fallback,
		Retries: t.Retries, Usage: t.Usage, Batch: t.Batch, Offset: offset, Length: int64(len(line))})
}

// call finds one full call record by ID, from the log or from an older inline save.
func findCall(raw json.RawMessage, logPath, id string) ([]byte, error) {
	var saved struct {
		Calls  []callSummary     `json:"calls"`
		Traces []json.RawMessage `json:"traces"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return nil, err
	}
	for _, call := range saved.Calls {
		if call.ID == id {
			return readCall(logPath, call.Offset, call.Length)
		}
	}
	for _, inline := range saved.Traces {
		var head struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(inline, &head) == nil && head.ID == id {
			return inline, nil
		}
	}
	return nil, errors.New("unknown call")
}
