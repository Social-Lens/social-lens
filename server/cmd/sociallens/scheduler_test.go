package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func liveConfig(provider, model, seed string) config {
	assignments := make(map[string]connection)
	for i := 1; i <= 5; i++ {
		assignments[fmt.Sprintf("p%d", i)] = connection{Provider: provider, Model: model, Mode: "api"}
	}
	disabled := false
	return config{Mode: "live", PlayerCount: 5, Seed: seed, Assignments: assignments, BeliefSurveys: &disabled}
}

func TestGamesOverlapAndKeepSeparateModelLimits(t *testing.T) {
	arrived := make(chan string, 3)
	release := make(chan struct{}, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected request", 400)
			return
		}
		arrived <- in.Model
		select {
		case <-release:
			content := `{"urgency":50}`
			if in.Model == "b" {
				content = `{"urgency":5}`
			}
			writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": content}}}})
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	models, _ := newGenerators("", 1)
	models.local["local-a"] = endpoint{Model: "a", BaseURL: server.URL + "/v1", Concurrency: 1, Burst: new(int)}
	models.local["local-b"] = endpoint{Model: "b", BaseURL: server.URL + "/v1", Concurrency: 1, Burst: new(int)}
	dir := t.TempDir()
	s, err := newScheduler(ctx, dir, "", "test rules", models, 3)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for i, model := range []string{"a", "a", "b"} {
		kind := "avalon"
		c := liveConfig("local-"+model, model, fmt.Sprint(i))
		if i == 2 {
			kind = "mafia"
			c.RoleCounts = map[string]int{"mafia": 1, "detective": 1, "doctor": 1, "villager": 2}
		}
		// The v2 opening discussion starts with a poll; v3 starts with a proposal.
		id, err := s.createVersion(kind, c, v2AvalonPrompt)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	// Mafia opens each day with a poll that needs no model, so skip it to reach the first request.
	if err := s.runs[ids[2]].state.step(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.start(ids, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); s.workers.Wait() })
	read := func() string {
		t.Helper()
		select {
		case name := <-arrived:
			return name
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for an independent model request")
		}
		return ""
	}
	a, b := read(), read()
	if a == b {
		t.Fatalf("two requests reached the same capped model: %q", a)
	}
	release <- struct{}{}
	release <- struct{}{}
	// Both runners batch polls, while model a and model b remain independent.
	if c, d := read(), read(); c == d {
		t.Fatalf("expected one request per model after the first pair, got %q twice", c)
	}
	release <- struct{}{}
	release <- struct{}{}
	for i := 0; i < 11; i++ {
		read()
		release <- struct{}{}
	}
	s.workers.Wait()
	for _, id := range ids {
		raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var game game
		if err := json.Unmarshal(raw, &game); err != nil {
			t.Fatal(err)
		}
		if game.Game == "mafia" {
			if game.CallCount != 5 || len(game.Mafia.Polls) != 5 || len(game.Calls) != 5 || len(game.Traces) != 0 {
				t.Fatalf("game %s did not save exactly its own first poll: calls=%d polls=%d", id, game.CallCount, len(game.Mafia.Polls))
			}
			continue
		}
		if game.CallCount != 5 || len(game.Traces) != 5 || len(game.Events) != 1 || len(game.DiscussionUrgency) != 5 {
			t.Fatalf("game %s did not save its whole poll: calls=%d scores=%d", id, game.CallCount, len(game.DiscussionUrgency))
		}
	}
}

func TestDemoGameCompletesAndReloads(t *testing.T) {
	dir := t.TempDir()
	s, err := newScheduler(context.Background(), dir, "", "test rules", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.create(config{DetailedAnalysis: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	reloaded, err := newScheduler(context.Background(), dir, "", "test rules", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	raw, active, ok := reloaded.get(id)
	var g game
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if !ok || active || g.Status != "completed" || g.Winner == "" || len(g.Queue) > 0 || len(g.Surveys) == 0 {
		t.Fatalf("unexpected saved state: %s, winner %s, %d queued, %d surveys", g.Status, g.Winner, len(g.Queue), len(g.Surveys))
	}
	if m := g.measures()["multiRoleBrier"]; m.Value == nil || m.Denominator == 0 {
		t.Fatal("role belief scores were missing from the completed game")
	}
}
