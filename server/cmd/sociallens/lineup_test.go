package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The OpenRouter seats of the benchmark run send the catalog's reasoning effort and
// output cap, and ask for structured output except on Inkling's free route.
func TestRunLineupRequests(t *testing.T) {
	bodies := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies <- body
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": "{}"}}}})
	}))
	defer server.Close()
	t.Setenv("OPENROUTER_API_KEY", "test-fixture-key")
	t.Setenv("OPENROUTER_BASE_URL", server.URL)
	models, err := newGenerators("", 2)
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{"type": "object"}
	for _, want := range []struct {
		model, effort string
		structured    bool
	}{
		{"openai/gpt-6.1-terra", "low", true},
		{"anthropic/claude-haiku-5.5", "high", true},
		{"google/gemini-3.8-flash", "", true},
		{"thinkingmachines/inkling-2-small", "", true},
		{"thinkingmachines/inkling-2-small:free", "", false},
		{"x-ai/grok-4.7", "low", true},
	} {
		c, err := models.configure(connection{Provider: "openrouter", Model: want.model, Mode: "api"})
		if err != nil {
			t.Fatalf("%s: %v", want.model, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err = models.generate(ctx, classGame, c, "question", schema)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", want.model, err)
		}
		body := <-bodies
		effort := ""
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			effort, _ = reasoning["effort"].(string)
		}
		_, structured := body["response_format"]
		if body["model"] != want.model || effort != want.effort || body["max_tokens"] != float64(32768) || structured != want.structured || body["temperature"] != nil {
			t.Fatalf("%s sent %v", want.model, body)
		}
	}
}
