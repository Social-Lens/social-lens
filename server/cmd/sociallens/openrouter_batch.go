package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// batcher sends OpenRouter survey requests through OpenRouter's Batch API,
// which usually costs half the normal price and answers within minutes to hours.
// OpenRouter accepts a batch only when its requests differ in their messages
// alone (Gemini batches with two survey schemas were refused), so requests are
// gathered per model and per configuration: the body without its messages, which
// for a survey changes with the living players. A group is submitted as one batch
// once no request has joined it for a short while, and polled until it finishes.
// Each caller waits for its own reply, so a batched reply is handled like any
// other. A request with an error result is sent again in a later batch, up to twice.
type batcher struct {
	g        *generators
	quiet    time.Duration // submit a model's requests once none has joined for this long
	poll     time.Duration // time between status checks of a submitted batch
	maxItems int
	maxBytes int

	mu       sync.Mutex
	drafts   map[string]*batchDraft // requests gathered per model and configuration, not yet submitted
	seq      int64
	inFlight map[string]int // submitted batch ID -> requests waiting on it

	// The journal lists every submitted batch with a hash of each request body, so a
	// restarted server polls the batches still running and hands their replies to
	// the same surveys when they are asked again, instead of paying for them twice.
	journal   *os.File
	recovered map[string]*recoveredRequest // request body hash -> its place in an earlier batch
}

// recoveredRequest is a request submitted before a restart.
type recoveredRequest struct {
	custom string
	done   bool
	result batchResult
	waiter chan batchResult // set once a survey asks for it again
}

type journalLine struct {
	Batch    string        `json:"batch"`
	Model    string        `json:"model,omitempty"`
	Requests []journalItem `json:"requests,omitempty"`
	Finished string        `json:"finished,omitempty"`
}

type journalItem struct {
	Custom string `json:"custom"`
	Hash   string `json:"hash"`
}

type batchDraft struct {
	model string
	items []*batchItem
	size  int
	timer *time.Timer
}

type batchItem struct {
	group  string // model and configuration; requests of one group share a batch
	hash   string // of the whole body, for the journal
	custom string
	body   json.RawMessage
	tries  int
	done   chan batchResult // buffered, so an abandoned request never blocks
}

type batchResult struct {
	reply modelResponse
	err   error
}

// batchStatus is the part of OpenRouter's batch object the runner reads.
type batchStatus struct {
	ID            string             `json:"id"`
	Status        string             `json:"status"`
	Provider      json.RawMessage    `json:"provider"`
	RequestCounts map[string]int     `json:"request_counts"`
	Usage         map[string]any     `json:"usage"`
	Results       []batchEntryResult `json:"results"`
	Error         *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type batchEntryResult struct {
	CustomID string `json:"custom_id"`
	Response *struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	} `json:"response"`
	Error json.RawMessage `json:"error"`
}

var errBatchTooLarge = errors.New("batch too large")

func newBatcher(g *generators) *batcher {
	return &batcher{g: g, quiet: 20 * time.Second, poll: time.Minute, maxItems: 1000, maxBytes: 100 << 20,
		drafts: make(map[string]*batchDraft), inFlight: make(map[string]int), recovered: make(map[string]*recoveredRequest)}
}

// openJournal reads the batch journal at path, starts polling every batch it
// lists as unfinished, and appends new batches to it.
func (b *batcher) openJournal(path string) error {
	pending := make(map[string]journalLine)
	var order []string
	if raw, err := os.ReadFile(path); err == nil {
		for _, text := range strings.Split(string(raw), "\n") {
			var line journalLine
			if json.Unmarshal([]byte(text), &line) != nil || line.Batch == "" {
				continue
			}
			if line.Finished != "" {
				delete(pending, line.Batch)
			} else if _, seen := pending[line.Batch]; !seen {
				pending[line.Batch] = line
				order = append(order, line.Batch)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b.journal = file
	for _, id := range order {
		line, ok := pending[id]
		if !ok {
			continue
		}
		requests := make(map[string]*recoveredRequest, len(line.Requests))
		b.mu.Lock()
		for _, r := range line.Requests {
			if _, taken := b.recovered[r.Hash]; !taken {
				request := &recoveredRequest{custom: r.Custom}
				b.recovered[r.Hash], requests[r.Custom] = request, request
			}
		}
		b.inFlight[id] += len(requests)
		b.mu.Unlock()
		log.Printf("openrouter batch %s for %s: polling again after a restart, %d requests", id, line.Model, len(requests))
		go b.resume(id, line.Model, requests)
	}
	return nil
}

func (b *batcher) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.journal != nil {
		b.journal.Close()
		b.journal = nil
	}
}

func (b *batcher) note(line journalLine) {
	if b.journal == nil {
		return
	}
	raw, _ := json.Marshal(line)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.journal == nil {
		return
	}
	if _, err := b.journal.Write(append(raw, '\n')); err != nil {
		log.Printf("openrouter batch journal: %v", err)
	}
}

// resume waits for a batch submitted before a restart and keeps each reply
// until its survey is asked again.
func (b *batcher) resume(id, model string, requests map[string]*recoveredRequest) {
	status, err := b.wait(id)
	b.track(id, -len(requests))
	finished := status.Status
	if err != nil && finished == "" {
		finished = "unreadable"
	}
	b.note(journalLine{Batch: id, Finished: finished})
	if err == nil {
		log.Printf("openrouter batch %s for %s done after a restart: counts %v, usage %v", id, model, status.RequestCounts, status.Usage)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for custom, request := range requests {
		request.done, request.result = true, batchResult{err: err}
		if err == nil {
			request.result = status.result(custom)
		}
		if request.waiter != nil {
			request.waiter <- request.result
		}
	}
}

// attach returns the reply channel of an identical request submitted before a
// restart, or nil. Each earlier request answers one survey.
func (b *batcher) attach(hash string) chan batchResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	request := b.recovered[hash]
	if request == nil {
		return nil
	}
	delete(b.recovered, hash)
	request.waiter = make(chan batchResult, 1)
	if request.done {
		request.waiter <- request.result
	}
	return request.waiter
}

// result reads the reply to one request of a finished batch.
func (status batchStatus) result(custom string) batchResult {
	var r batchResult
	i := slices.IndexFunc(status.Results, func(x batchEntryResult) bool { return x.CustomID == custom })
	switch {
	case i < 0:
		r.err = fmt.Errorf("openrouter batch %s returned no result for request %s", status.ID, custom)
	case status.Results[i].Response == nil || status.Results[i].Response.StatusCode != http.StatusOK:
		r.err = fmt.Errorf("openrouter batch %s request failed: %s", status.ID, truncate(string(status.Results[i].Error), 300))
	default:
		if err := json.Unmarshal(status.Results[i].Response.Body, &r.reply); err != nil {
			r.err = fmt.Errorf("openrouter batch %s returned an unreadable reply: %w", status.ID, err)
		} else {
			r.reply.batch = status.ID
			r.err = complete(r.reply, "openrouter")
		}
	}
	return r
}

// batching says whether a survey on this connection goes through the batcher.
func (g *generators) batching(c connection) bool {
	return g.batches != nil && c.Provider == "openrouter"
}

// send queues one request and waits for its reply. The body is the one the
// normal endpoint would get, without the options the Batch API rejects.
func (b *batcher) send(ctx context.Context, c connection, prompt string, schema map[string]any) (modelResponse, error) {
	body, _, _, _, err := b.g.request(c, prompt, schema)
	if err != nil {
		return modelResponse{}, err
	}
	delete(body, "provider")
	delete(body, "stream")
	messages := body["messages"]
	delete(body, "messages")
	configuration, err := json.Marshal(body)
	if err != nil {
		return modelResponse{}, err
	}
	body["messages"] = messages
	raw, err := json.Marshal(body)
	if err != nil {
		return modelResponse{}, err
	}
	sum, whole := sha256.Sum256(configuration), sha256.Sum256(raw)
	hash := hex.EncodeToString(whole[:])
	// The same request already submitted before a restart answers this survey,
	// unless its batch failed it, in which case it is submitted again.
	if waiter := b.attach(hash); waiter != nil {
		select {
		case r := <-waiter:
			if r.err == nil || errors.Is(r.err, errIncompleteOutput) {
				return r.reply, r.err
			}
		case <-ctx.Done():
			return modelResponse{}, ctx.Err()
		}
	}
	item := &batchItem{group: c.Model + " " + hex.EncodeToString(sum[:8]), hash: hash, body: raw, done: make(chan batchResult, 1)}
	b.add(c.Model, item)
	select {
	case r := <-item.done:
		return r.reply, r.err
	case <-ctx.Done():
		return modelResponse{}, ctx.Err()
	}
}

func (b *batcher) add(model string, item *batchItem) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	item.custom = fmt.Sprintf("r%d", b.seq)
	d := b.drafts[item.group]
	if d == nil {
		d = &batchDraft{model: model}
		b.drafts[item.group] = d
		d.timer = time.AfterFunc(b.quiet, func() { b.flush(item.group, d) })
	} else {
		d.timer.Reset(b.quiet)
	}
	d.items = append(d.items, item)
	d.size += len(item.body)
	if len(d.items) >= b.maxItems || d.size >= b.maxBytes {
		d.timer.Stop()
		delete(b.drafts, item.group)
		go b.run(model, d.items)
	}
}

func (b *batcher) flush(group string, d *batchDraft) {
	b.mu.Lock()
	if b.drafts[group] != d {
		b.mu.Unlock()
		return
	}
	delete(b.drafts, group)
	b.mu.Unlock()
	b.run(d.model, d.items)
}

// run submits one batch, waits for it and hands every request its reply.
func (b *batcher) run(model string, items []*batchItem) {
	status, err := b.submit(model, items)
	if errors.Is(err, errBatchTooLarge) && len(items) > 1 {
		half := len(items) / 2
		go b.run(model, items[:half])
		b.run(model, items[half:])
		return
	}
	if err == nil {
		id := status.ID
		line := journalLine{Batch: id, Model: model, Requests: make([]journalItem, len(items))}
		for i, item := range items {
			line.Requests[i] = journalItem{Custom: item.custom, Hash: item.hash}
		}
		b.note(line)
		b.track(id, len(items))
		status, err = b.wait(id)
		b.track(id, -len(items))
		finished := status.Status
		if finished == "" {
			finished = "unreadable"
		}
		b.note(journalLine{Batch: id, Finished: finished})
	}
	if err != nil {
		log.Printf("openrouter batch for %s (%d requests): %v", model, len(items), err)
		for _, item := range items {
			item.done <- batchResult{err: err}
		}
		return
	}
	log.Printf("openrouter batch %s for %s done: %d requests, counts %v, usage %v", status.ID, model, len(items), status.RequestCounts, status.Usage)
	for _, item := range items {
		r := status.result(item.custom)
		if r.err != nil && !errors.Is(r.err, errIncompleteOutput) && item.tries < 2 {
			item.tries++
			b.add(model, item)
			continue
		}
		item.done <- r
	}
}

func (b *batcher) track(id string, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inFlight[id] += n; b.inFlight[id] <= 0 {
		delete(b.inFlight, id)
	}
}

// usage reports requests still being gathered and batches still running.
func (b *batcher) usage() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	gathering := make(map[string]int, len(b.drafts))
	for _, d := range b.drafts {
		gathering[d.model] += len(d.items)
	}
	waiting := 0
	for _, n := range b.inFlight {
		waiting += n
	}
	return map[string]any{"gathering": gathering, "batchesRunning": len(b.inFlight), "requestsInRunningBatches": waiting}
}

// submit posts the batch. Rate limits and server errors are waited out for up to
// three hours; other refusals are final.
func (b *batcher) submit(model string, items []*batchItem) (batchStatus, error) {
	type entry struct {
		CustomID string          `json:"custom_id"`
		Body     json.RawMessage `json:"body"`
	}
	// OpenRouter reads the body as a stream and needs every field before requests.
	request := struct {
		Endpoint         string  `json:"endpoint"`
		Model            string  `json:"model"`
		CompletionWindow string  `json:"completion_window"`
		Requests         []entry `json:"requests"`
	}{"/v1/chat/completions", model, "24h", make([]entry, len(items))}
	for i, item := range items {
		request.Requests[i] = entry{item.custom, item.body}
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return batchStatus{}, err
	}
	deadline := time.Now().Add(3 * time.Hour)
	for {
		status, code, wait, err := b.exchange(http.MethodPost, "", raw)
		switch {
		case err == nil:
			log.Printf("openrouter batch %s for %s submitted: %d requests, %d bytes", status.ID, model, len(items), len(raw))
			return status, nil
		case code == http.StatusRequestEntityTooLarge:
			return status, errBatchTooLarge
		case code != 0 && code != http.StatusTooManyRequests && code < 500:
			return status, err
		case time.Now().After(deadline):
			return status, fmt.Errorf("gave up submitting after three hours: %w", err)
		}
		log.Printf("openrouter batch for %s not submitted yet: %v", model, err)
		time.Sleep(wait)
	}
}

// wait polls a submitted batch until it finishes.
func (b *batcher) wait(id string) (batchStatus, error) {
	for misses := 0; ; {
		time.Sleep(b.poll)
		status, code, _, err := b.exchange(http.MethodGet, "/"+id, nil)
		if err != nil {
			// The batch keeps running on OpenRouter's side, so only a missing batch is final.
			misses++
			if code == http.StatusPaymentRequired || code == http.StatusNotFound || code == http.StatusGone || misses > 120 {
				return batchStatus{ID: id}, fmt.Errorf("openrouter batch %s could not be read: %w", id, err)
			}
			continue
		}
		misses = 0
		switch status.Status {
		case "completed":
			return status, nil
		case "failed", "expired", "cancelled":
			reason := ""
			if status.Error != nil {
				reason = ": " + status.Error.Message
			}
			return status, fmt.Errorf("openrouter batch %s %s%s", id, status.Status, reason)
		}
	}
}

// exchange makes one call to the batches endpoint. It returns the HTTP status
// of a refusal and how long to wait before trying again.
func (b *batcher) exchange(method, path string, raw []byte) (batchStatus, int, time.Duration, error) {
	var status batchStatus
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var body io.Reader
	if raw != nil {
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(b.g.routerURL, "/")+"/batches"+path, body)
	if err != nil {
		return status, 0, time.Minute, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.g.apiKey)
	res, err := b.g.client.Do(req)
	if err != nil {
		return status, 0, time.Minute, fmt.Errorf("openrouter batch request failed: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<30))
	if err != nil {
		return status, 0, time.Minute, fmt.Errorf("openrouter batch response interrupted: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		wait := max(time.Minute, min(retryAfter(res.Header, time.Now()), maxRetryAfter))
		return status, res.StatusCode, wait, fmt.Errorf("openrouter batches HTTP %d: %s", res.StatusCode, truncate(b.g.redact(connection{Provider: "openrouter"}, string(data)), 300))
	}
	if err := json.Unmarshal(data, &status); err != nil || status.ID == "" {
		return status, 0, time.Minute, fmt.Errorf("openrouter batches returned an unreadable object: %v", err)
	}
	return status, res.StatusCode, 0, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
