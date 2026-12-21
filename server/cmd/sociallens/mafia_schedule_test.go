package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sync"
	"testing"
	"time"
)

func TestMafiaCallLogSurvivesACrash(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	runner, err := newScheduler(ctx, dir, "", "", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	id, err := runner.createKind("mafia", testMafiaConfig())
	if err != nil {
		t.Fatal(err)
	}
	entry := runner.runs[id]
	g := entry.state
	step := func() {
		if err := g.step(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 12; i++ {
		step()
	}
	if !runner.publish(entry) || g.CallCount == 0 {
		t.Fatal("could not save the first checkpoint")
	}
	saved := g.CallCount
	// More calls reach the log, the process dies before the next checkpoint, and
	// the last write is cut off halfway.
	for g.CallCount == saved {
		step()
	}
	unsaved := g.CallCount - saved
	file, err := os.OpenFile(runner.logPath(id), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.WriteString(`{"id":"cut-off","prompt":"half a rec`)
	file.Close()

	runner, err = newScheduler(ctx, dir, "", "", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err = runner.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	runner.workers.Wait()
	raw, _, ok := runner.get(id)
	var done game
	if !ok || json.Unmarshal(raw, &done) != nil || done.Status != "completed" {
		t.Fatalf("the game did not finish after the restart: %s %s", done.Status, done.Error)
	}
	if runner.runs[id].state != nil {
		t.Fatal("a finished game should be unloaded")
	}
	logged, _ := os.ReadFile(runner.logPath(id))
	lines := bytes.Split(bytes.TrimSpace(logged), []byte("\n"))
	seen := make(map[string]bool)
	for _, line := range lines {
		var call trace
		if err := json.Unmarshal(line, &call); err != nil || seen[call.ID] {
			t.Fatalf("the log holds a broken or repeated record %q: %v", call.ID, err)
		}
		seen[call.ID] = true
	}
	// The calls made before the crash stay in the log and keep their numbers.
	if len(lines) != done.CallCount || len(done.Calls) != len(lines)-unsaved {
		t.Fatalf("expected %d log records with %d unsaved, got %d records and %d entries", done.CallCount, unsaved, len(lines), len(done.Calls))
	}
	for _, call := range done.Calls {
		var full trace
		record, err := readCall(runner.logPath(id), call.Offset, call.Length)
		if err != nil || json.Unmarshal(record, &full) != nil || full.ID != call.ID {
			t.Fatalf("call %s does not point at its own record", call.ID)
		}
	}
	if record, err := findCall(raw, runner.logPath(id), done.Calls[0].ID); err != nil || !bytes.Contains(record, []byte(`"prompt"`)) {
		t.Fatalf("could not read one call by ID: %v", err)
	}
}

var promptSelf = regexp.MustCompile(`"self":\{"id":"(p\d+)"`)

// A scripted model server that also records what ran when, per model.
type observedServer struct {
	mu      sync.Mutex
	clock   int
	seen    map[string]*observedModel
	slow    func(model, kind, player string) time.Duration
	choices map[string]int
}

type observedModel struct {
	running, surveysRunning, mostRunning, mostSurveys, mostGameplay int
	firstGame, lastGame, firstSurvey, lastSurveyDone                int
	calls                                                           int
}

func (o *observedServer) handle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model    string `json:"model"`
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
		Format struct {
			JSONSchema struct {
				Schema struct {
					Properties map[string]map[string]any `json:"properties"`
				} `json:"schema"`
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) == 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	props := body.Format.JSONSchema.Schema.Properties
	options := func(field string) []any {
		spec := props[field]
		if variants, ok := spec["anyOf"].([]any); ok && len(variants) > 0 {
			spec, _ = variants[0].(map[string]any)
		}
		values, _ := spec["enum"].([]any)
		return values
	}
	player := ""
	if match := promptSelf.FindStringSubmatch(body.Messages[0].Content); match != nil {
		player = match[1]
	}
	kind, out := "target", map[string]any{}
	switch {
	case props["roleBeliefs"] != nil:
		kind = "survey"
		items, _ := props["roleBeliefs"]["items"].(map[string]any)
		fields, _ := items["properties"].(map[string]any)
		ids, _ := fields["player"].(map[string]any)
		even := map[string]any{"mafia": .25, "detective": .25, "doctor": .25, "villager": .25}
		var rows []any
		for _, id := range ids["enum"].([]any) {
			rows = append(rows, map[string]any{"player": id, "probabilities": even})
		}
		out["roleBeliefs"], out["perceivedRole"], out["intendedVote"] = rows, even, options("intendedVote")[0]
	case props["urgency"] != nil:
		kind, out["urgency"] = "urgency", 5
	case props["text"] != nil:
		kind = "speech"
		out["text"], out["intendedTarget"], out["yieldTo"] = "A statement.", nil, nil
	default:
		if targets := options("target"); len(targets) > 0 {
			out["target"] = targets[0]
		} else {
			out["target"] = nil
		}
	}
	o.mu.Lock()
	m := o.seen[body.Model]
	if m == nil {
		m = &observedModel{}
		o.seen[body.Model] = m
	}
	o.clock++
	m.calls++
	m.running++
	m.mostRunning = max(m.mostRunning, m.running)
	if kind == "survey" {
		m.surveysRunning++
		m.mostSurveys = max(m.mostSurveys, m.surveysRunning)
		if m.firstSurvey == 0 {
			m.firstSurvey = o.clock
		}
	} else {
		m.mostGameplay = max(m.mostGameplay, m.running-m.surveysRunning)
		if m.firstGame == 0 {
			m.firstGame = o.clock
		}
		m.lastGame = o.clock
	}
	o.mu.Unlock()
	if o.slow != nil {
		time.Sleep(o.slow(body.Model, kind, player))
	}
	o.mu.Lock()
	o.clock++
	m.running--
	if kind == "survey" {
		m.surveysRunning--
		m.lastSurveyDone = o.clock
	}
	o.mu.Unlock()
	raw, _ := json.Marshal(out)
	writeJSON(w, 200, map[string]any{"id": "x", "model": body.Model,
		"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": string(raw)}}}})
}

func liveMafia(provider string) config {
	assignments := make(map[string]connection)
	for i := 1; i <= 5; i++ {
		assignments[fmt.Sprintf("p%d", i)] = connection{Provider: provider, Model: provider, Mode: "api"}
	}
	return config{Mode: "live", Seed: "schedule", Assignments: assignments,
		MafiaConfig: MafiaConfig{RoleCounts: map[string]int{"mafia": 1, "detective": 1, "doctor": 1, "villager": 2}}}
}

func TestSurveysRunBesideGameplayAndFreeTheGameSlot(t *testing.T) {
	saved := surveySaveEvery
	surveySaveEvery = 20 * time.Millisecond
	defer func() { surveySaveEvery = saved }()
	observed := &observedServer{seen: make(map[string]*observedModel), slow: func(_, kind, _ string) time.Duration {
		if kind == "survey" {
			return 4 * time.Millisecond // surveys outlast the game they belong to
		}
		return time.Millisecond
	}}
	server := httptest.NewServer(http.HandlerFunc(observed.handle))
	defer server.Close()
	fill, burst := 2, 2
	models, _ := newGenerators("", 1)
	for _, name := range []string{"one", "two"} {
		models.local[name] = endpoint{Model: name, BaseURL: server.URL, Concurrency: fill, Burst: &burst}
	}
	dir := t.TempDir()
	// One game slot: the second game can only start when the first frees it.
	s, err := newScheduler(context.Background(), dir, "", "rules", models, 1)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, name := range []string{"one", "two"} {
		id, err := s.createKind("mafia", liveMafia(name))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err = s.start(ids, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	total := 0
	for _, id := range ids {
		raw, _, ok := s.get(id)
		var g game
		if !ok || json.Unmarshal(raw, &g) != nil {
			t.Fatal("a finished game is unavailable")
		}
		m := g.Mafia
		if g.Status != "completed" || g.Winner == "" || len(m.Jobs) == 0 || len(m.Reports) != len(m.Jobs) || len(m.FailedReports) != 0 || m.NextSurvey != len(m.Jobs) {
			t.Fatalf("game %s: %s, %d of %d surveys, error %q", id, g.Status, len(m.Reports), len(m.Jobs), g.Error)
		}
		for i, report := range m.Reports {
			if report.Job != i {
				t.Fatalf("survey answers of %s are not in survey order", id)
			}
		}
		total += g.CallCount
	}
	one, two := observed.seen["one"], observed.seen["two"]
	first, second := one, two
	if two.firstGame < one.firstGame {
		first, second = two, one
	}
	for name, m := range observed.seen {
		if m.mostSurveys > fill || m.mostRunning > fill+burst {
			t.Fatalf("%s ran %d surveys and %d requests at once, over its limits of %d and %d", name, m.mostSurveys, m.mostRunning, fill, fill+burst)
		}
		if m.mostGameplay < 2 {
			t.Fatalf("%s never had two gameplay requests in flight, so polls were not sent together", name)
		}
		if m.firstSurvey == 0 || m.firstSurvey > m.lastGame {
			t.Fatalf("%s answered no survey while its game was still being played", name)
		}
	}
	if second.firstGame > first.lastSurveyDone {
		t.Fatal("the second game waited for the first game's surveys instead of its gameplay")
	}
	started := 0
	for _, row := range models.dispatch.usage() {
		started += row.GameplayStarted + row.SurveysStarted
		if row.GameplayRunning+row.SurveysRunning+row.GameplayWaiting+row.SurveysWaiting != 0 || row.SurveysStarted == 0 {
			t.Fatalf("unexpected final usage %+v", row)
		}
	}
	if started != total || one.calls+two.calls != total {
		t.Fatalf("the dispatcher started %d requests, the server saw %d and the games recorded %d", started, one.calls+two.calls, total)
	}
}

func TestBatchedAnswersAreAppliedInQueueOrder(t *testing.T) {
	observed := &observedServer{seen: make(map[string]*observedModel), slow: func(_, kind, player string) time.Duration {
		if kind == "urgency" && player == "p1" {
			return 60 * time.Millisecond // the first player in the queue answers last
		}
		return 15 * time.Millisecond
	}}
	server := httptest.NewServer(http.HandlerFunc(observed.handle))
	defer server.Close()
	models, _ := newGenerators("", 8)
	models.local["one"] = endpoint{Model: "one", BaseURL: server.URL}
	c := liveMafia("one")
	off := false
	c.BeliefSurveys = &off
	g, err := newMafia(c, "rules")
	if err != nil {
		t.Fatal(err)
	}
	for len(g.Mafia.Polls) == 0 {
		if err = g.step(context.Background(), models); err != nil {
			t.Fatal(err)
		}
	}
	if len(g.Mafia.Polls) != 5 || observed.seen["one"].mostRunning < 5 {
		t.Fatalf("expected the five poll answers in one step, got %d with %d in flight", len(g.Mafia.Polls), observed.seen["one"].mostRunning)
	}
	for i, answer := range g.Mafia.Polls {
		if answer.Player != fmt.Sprintf("p%d", i+1) {
			t.Fatalf("poll answers were stored in arrival order: %+v", g.Mafia.Polls)
		}
	}
	if last := g.Traces[len(g.Traces)-1]; last.Action.Player != "p1" {
		t.Fatalf("the slow answer should be recorded last, got %s", last.Action.Player)
	}
}
