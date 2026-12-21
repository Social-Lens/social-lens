package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// With surveys held, a game's first survey is asked after its last gameplay request.
func TestSurveysWaitForTheGameToBeDecided(t *testing.T) {
	observed := &observedServer{seen: make(map[string]*observedModel)}
	server := httptest.NewServer(http.HandlerFunc(observed.handle))
	defer server.Close()
	models, err := newGenerators(writeManifest(t, fmt.Sprintf(`{"servers":[{"provider":"one","model":"one","baseUrl":%q,"concurrency":4}]}`, server.URL)), 4)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 3)
	if err != nil {
		t.Fatal(err)
	}
	s.surveysAfterGameplay = true
	id, err := s.createKind("mafia", liveMafia("one"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	g := loadedGame(t, s, id)
	m := observed.seen["one"]
	if g.Status != "completed" || m.firstSurvey == 0 || m.firstSurvey < m.lastGame || g.mafiaOpenSurvey() >= 0 {
		t.Fatalf("status %s %s; first survey at %d, last gameplay at %d", g.Status, g.Error, m.firstSurvey, m.lastGame)
	}
}

func loadedGame(t *testing.T, s *scheduler, id string) game {
	t.Helper()
	raw, _, _ := s.get(id)
	var g game
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// fakeBatches plays OpenRouter: chat completions for gameplay, and the Batch API,
// which answers each batch on its second status check.
type fakeBatches struct {
	t        *testing.T
	observed *observedServer
	mu       sync.Mutex
	batches  map[string][]map[string]any // batch ID -> its requests
	polls    map[string]int
	surveys  int // surveys sent to chat completions instead of a batch
	failOne  bool
	refuse   bool
}

func (f *fakeBatches) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw := new(bytes.Buffer)
	raw.ReadFrom(r.Body)
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/chat/completions":
		if strings.Contains(raw.String(), "roleBeliefs") {
			f.mu.Lock()
			f.surveys++
			f.mu.Unlock()
		}
		r.Body = http.NoBody
		f.observed.handle(w, httptest.NewRequest(http.MethodPost, "/chat/completions", bytes.NewReader(raw.Bytes())))
	case r.Method == http.MethodPost && r.URL.Path == "/batches":
		if f.refuse {
			http.Error(w, `{"error":{"message":"no batch variant"}}`, http.StatusBadRequest)
			return
		}
		// Every field must come before the requests, which are read last.
		if !strings.HasPrefix(raw.String(), `{"endpoint":"/v1/chat/completions","model":"test/model","completion_window":"24h","requests":[`) {
			http.Error(w, "fields after requests", http.StatusBadRequest)
			return
		}
		var body struct {
			Requests []map[string]any `json:"requests"`
		}
		if err := json.Unmarshal(raw.Bytes(), &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Like OpenRouter's Gemini batches, the requests may differ only in their messages.
		var first []byte
		for i, request := range body.Requests {
			inner := request["body"].(map[string]any)
			if inner["provider"] != nil || inner["stream"] != nil || inner["response_format"] == nil {
				http.Error(w, "unsupported option", http.StatusUnprocessableEntity)
				return
			}
			rest := make(map[string]any)
			for k, v := range inner {
				if k != "messages" {
					rest[k] = v
				}
			}
			configuration, _ := json.Marshal(rest)
			if i == 0 {
				first = configuration
			} else if !bytes.Equal(configuration, first) {
				http.Error(w, "cannot share an upstream input with the requests before it", http.StatusBadRequest)
				return
			}
		}
		f.mu.Lock()
		id := fmt.Sprintf("batch_%d", len(f.batches)+1)
		f.batches[id] = body.Requests
		f.mu.Unlock()
		writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": "validating"})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/batches/"):
		id := strings.TrimPrefix(r.URL.Path, "/batches/")
		f.mu.Lock()
		requests, ok := f.batches[id]
		f.polls[id]++
		first := f.polls[id] == 1
		fail := f.failOne && !first
		if fail {
			f.failOne = false
		}
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if first {
			writeJSON(w, 200, map[string]any{"id": id, "status": "in_progress"})
			return
		}
		var results []any
		for i, request := range requests {
			if fail && i == 0 {
				results = append(results, map[string]any{"custom_id": request["custom_id"], "response": nil,
					"error": map[string]any{"type": "server_error", "message": "upstream failed"}})
				continue
			}
			inner, _ := json.Marshal(request["body"])
			reply := httptest.NewRecorder()
			f.observed.handle(reply, httptest.NewRequest(http.MethodPost, "/chat/completions", bytes.NewReader(inner)))
			results = append(results, map[string]any{"custom_id": request["custom_id"],
				"response": map[string]any{"status_code": 200, "body": json.RawMessage(reply.Body.Bytes())}})
		}
		writeJSON(w, 200, map[string]any{"id": id, "status": "completed", "results": results,
			"request_counts": map[string]int{"total": len(requests)}, "usage": map[string]any{"cost": 0.01}})
	default:
		http.NotFound(w, r)
	}
}

func batchedScheduler(t *testing.T, fake *fakeBatches) *scheduler {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	t.Setenv("OPENROUTER_API_KEY", "test-fixture-key")
	t.Setenv("OPENROUTER_BASE_URL", server.URL)
	models, err := newGenerators("", 4)
	if err != nil {
		t.Fatal(err)
	}
	models.batches = newBatcher(models)
	models.batches.quiet, models.batches.poll = 30*time.Millisecond, 10*time.Millisecond
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 3)
	if err != nil {
		t.Fatal(err)
	}
	s.surveysAfterGameplay = true
	return s
}

func openRouterMafia() config {
	c := liveMafia("openrouter")
	for id := range c.Assignments {
		c.Assignments[id] = connection{Provider: "openrouter", Model: "test/model", Mode: "api"}
	}
	return c
}

// OpenRouter surveys go through the Batch API once the game is decided, while
// gameplay uses chat completions. A request with an error result is sent again.
func TestOpenRouterSurveysGoThroughBatches(t *testing.T) {
	fake := &fakeBatches{t: t, observed: &observedServer{seen: make(map[string]*observedModel)},
		batches: make(map[string][]map[string]any), polls: make(map[string]int), failOne: true}
	s := batchedScheduler(t, fake)
	id, err := s.createKind("mafia", openRouterMafia())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	g := loadedGame(t, s, id)
	if g.Status != "completed" || len(g.Mafia.FailedReports) > 0 || len(g.Mafia.Reports) != len(g.Mafia.Jobs) {
		t.Fatalf("status %s %s, %d reports for %d surveys", g.Status, g.Error, len(g.Mafia.Reports), len(g.Mafia.Jobs))
	}
	if fake.surveys != 0 || len(fake.batches) < 2 {
		t.Fatalf("%d surveys went to chat completions, %d batches were sent", fake.surveys, len(fake.batches))
	}
	for _, c := range g.Calls {
		if (c.Action.Type == "probe") != (c.Batch != "") {
			t.Fatalf("call %s (%s) has batch %q", c.ID, c.Action.Type, c.Batch)
		}
	}
	if usage := s.models.batches.usage(); usage["batchesRunning"] != 0 {
		t.Fatalf("batches still running: %v", usage)
	}
}

// A refused batch stops that game's surveys and leaves it paused with the reason.
func TestARefusedBatchPausesTheSurveys(t *testing.T) {
	fake := &fakeBatches{t: t, observed: &observedServer{seen: make(map[string]*observedModel)},
		batches: make(map[string][]map[string]any), polls: make(map[string]int), refuse: true}
	s := batchedScheduler(t, fake)
	id, err := s.createKind("mafia", openRouterMafia())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	g := loadedGame(t, s, id)
	if g.Status != "paused" || g.Winner == "" || !strings.Contains(g.Error, "HTTP 400") || len(g.Mafia.Reports) != 0 {
		t.Fatalf("status %s, winner %q, error %q, %d reports", g.Status, g.Winner, g.Error, len(g.Mafia.Reports))
	}
}

// A restarted server reads the batch journal, polls the batch it had submitted
// and answers the same request from it, without submitting it again.
func TestARestartReusesSubmittedBatches(t *testing.T) {
	fake := &fakeBatches{t: t, observed: &observedServer{seen: make(map[string]*observedModel)},
		batches: make(map[string][]map[string]any), polls: make(map[string]int)}
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("OPENROUTER_API_KEY", "test-fixture-key")
	t.Setenv("OPENROUTER_BASE_URL", server.URL)
	journal := filepath.Join(t.TempDir(), "openrouter-batches.jsonl")
	start := func() *batcher {
		models, err := newGenerators("", 4)
		if err != nil {
			t.Fatal(err)
		}
		b := newBatcher(models)
		b.quiet, b.poll = 10*time.Millisecond, 20*time.Millisecond
		t.Cleanup(b.close)
		if err := b.openJournal(journal); err != nil {
			t.Fatal(err)
		}
		models.batches = b
		return b
	}
	c := connection{Provider: "openrouter", Model: "test/model", Mode: "api", MaxOutputTokens: 100}
	schema := map[string]any{"type": "object", "properties": map[string]any{"target": map[string]any{"enum": []any{"p1"}}}}
	first := start()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Give up once the batch is submitted, as a stopped server would.
		for {
			fake.mu.Lock()
			n := len(fake.batches)
			fake.mu.Unlock()
			if n > 0 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if _, err := first.send(ctx, c, "who?", schema); err == nil {
		t.Fatal("the first server got a reply before it stopped")
	}
	second := start()
	reply, err := second.send(context.Background(), c, "who?", schema)
	if err != nil || reply.batch != "batch_1" || len(reply.Choices) == 0 {
		t.Fatalf("reply %+v, %v", reply, err)
	}
	// A different request is submitted as usual, and a third start finds nothing left to poll.
	if _, err := second.send(context.Background(), c, "who else?", schema); err != nil || len(fake.batches) != 2 {
		t.Fatalf("%v, %d batches", err, len(fake.batches))
	}
	if third := start(); len(third.recovered) != 0 || len(third.inFlight) != 0 {
		t.Fatalf("a third start polls %v", third.inFlight)
	}
}
