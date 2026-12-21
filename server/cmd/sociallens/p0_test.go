package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestManifestReasoningAndAuthentication(t *testing.T) {
	const key = "test-fixture-key"
	t.Setenv("OBSERVATORY_TEST_KEY", key)
	messages := make(chan map[string]any, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-Test") != "research" {
			http.Error(w, "bad settings", http.StatusBadRequest)
			return
		}
		messages <- body
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "{}"}}}})
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "models.json")
	data, _ := json.Marshal(map[string]any{"servers": []endpoint{
		{Provider: "direct", Model: "test-model", BaseURL: server.URL, APIKeyEnv: "OBSERVATORY_TEST_KEY",
			Headers: map[string]string{"X-Test": "research"}, ReasoningLevel: "high", MaxOutputTokens: 9000,
			ReasoningParameter: "reasoning_effort", OutputTokenParameter: "max_completion_tokens"},
	}})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	generators, err := newGenerators(path, 2)
	if err != nil {
		t.Fatal(err)
	}
	c, err := generators.configure(connection{Provider: "direct", Model: "test-model", Mode: "api"})
	if err != nil || c.ReasoningLevel != "high" || c.MaxOutputTokens != 9000 {
		t.Fatalf("effective settings: %+v %v", c, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := generators.generate(ctx, classGame, c, "question", nil); err != nil {
		t.Fatal(err)
	}
	body := <-messages
	if body["reasoning_effort"] != "high" || body["max_completion_tokens"] != float64(9000) || body["temperature"] != nil {
		t.Fatalf("incorrect request: %v", body)
	}
	if value := generators.redact(c, key); value != "[redacted]" {
		t.Fatal("endpoint key was not redacted")
	}
	c.ReasoningLevel = "default"
	if _, err := generators.generate(ctx, classGame, c, "question", nil); err != nil {
		t.Fatal(err)
	}
	if body = <-messages; body["reasoning_effort"] != nil {
		t.Fatalf("default sent a reasoning override: %v", body)
	}
}

func TestAvalonFrozenSurveyExcludesLaterSpeech(t *testing.T) {
	requests := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 1 {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		requests <- body.Messages[0].Content
		http.Error(w, "intentional transport failure", http.StatusBadRequest)
	}))
	defer server.Close()
	models, _ := newGenerators("", 1)
	models.local["fixture"] = endpoint{Model: "test-model", BaseURL: server.URL}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s, err := newScheduler(ctx, t.TempDir(), "", "test rules", models, 1)
	if err != nil {
		t.Fatal(err)
	}
	config := liveConfig("fixture", "test-model", "frozen")
	config.BeliefSurveys = enabled()
	config.DetailedAnalysis = true
	id, err := s.create(config)
	if err != nil {
		t.Fatal(err)
	}
	g := s.runs[id].state
	g.emit(event{Type: "speech", Text: "a speech that happened after the checkpoint"})
	if err := g.avalonSurvey(ctx, models, 0); err == nil {
		t.Fatal("expected a transport failure")
	}
	prompt := <-requests
	if !strings.Contains(prompt, "Mission 1 begins.") || strings.Contains(prompt, "a speech that happened after the checkpoint") {
		t.Fatal("survey received the wrong history prefix")
	}
	// Five baseline surveys, and v3 freezes five more after the added speech.
	if len(g.AvalonJobs) != 10 || g.AvalonJobs[0].Status != "" || g.avalonOpenSurvey() != 0 || g.CallCount != 1 {
		t.Fatal("the baseline survey must remain resumable")
	}
}

func TestAvalonGameplayStartsWhileSurveyIsBlocked(t *testing.T) {
	surveyStarted, gameStarted := make(chan struct{}), make(chan struct{})
	var surveyOnce sync.Once
	var firstGame atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ResponseFormat struct {
				JSONSchema struct {
					Schema struct{ Properties map[string]any }
				} `json:"json_schema"`
			} `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid test request", http.StatusBadRequest)
			return
		}
		if body.ResponseFormat.JSONSchema.Schema.Properties["beliefs"] != nil {
			surveyOnce.Do(func() { close(surveyStarted) })
			<-r.Context().Done()
			return
		}
		if firstGame.CompareAndSwap(false, true) {
			select {
			case <-surveyStarted:
				close(gameStarted)
			case <-r.Context().Done():
				return
			}
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"urgency":50}`}}}})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	models, _ := newGenerators("", 2)
	burst := 1
	models.local["fixture"] = endpoint{Model: "test-model", BaseURL: server.URL, Burst: &burst}
	s, err := newScheduler(ctx, t.TempDir(), "", "test rules", models, 1)
	if err != nil {
		t.Fatal(err)
	}
	config := liveConfig("fixture", "test-model", "overlap")
	config.BeliefSurveys = enabled()
	config.DetailedAnalysis = true
	id, err := s.create(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		s.workers.Wait()
	}()
	for _, started := range []<-chan struct{}{surveyStarted, gameStarted} {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("no overlap between staged surveys and gameplay")
		}
	}
}
