package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

func writeManifest(t *testing.T, body string) string {
	t.Helper()
	manifest := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(manifest, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return manifest
}

// A model listed with two servers: each game stays on one of them, games take
// them in turn, and the dispatcher schedules each server as its own backend.
func TestGamesTakeTurnsOnAModelsServers(t *testing.T) {
	var hits [2]atomic.Int64
	var urls [2]string
	for i := range urls {
		observed := &observedServer{seen: make(map[string]*observedModel)}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits[i].Add(1)
			observed.handle(w, r)
		}))
		t.Cleanup(server.Close)
		urls[i] = server.URL
	}
	models, err := newGenerators(writeManifest(t, fmt.Sprintf(`{"servers":[{"provider":"one","model":"one","baseUrls":[%q,%q],"concurrency":2}]}`, urls[0], urls[1])), 4)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 3)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for range 3 {
		id, err := s.createKind("mafia", liveMafia("one"))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for n, id := range ids {
		raw, _, _ := s.get(id)
		var g game
		if err := json.Unmarshal(raw, &g); err != nil {
			t.Fatal(err)
		}
		for _, p := range g.Players {
			if p.Connection.Server != n%2 || g.Config.Assignments[p.ID].Server != n%2 {
				t.Fatalf("game %d seat %s uses server %d, want %d", n, p.ID, p.Connection.Server, n%2)
			}
		}
	}
	if err = s.start(ids, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	for _, id := range ids {
		raw, _, _ := s.get(id)
		var g game
		if json.Unmarshal(raw, &g) != nil || g.Status != "completed" {
			t.Fatalf("game %s did not finish: %s %s", id, g.Status, g.Error)
		}
	}
	// Games 0 and 2 use the first server, so it does about twice the work.
	if hits[0].Load() == 0 || hits[1].Load() == 0 || hits[0].Load() <= hits[1].Load() {
		t.Fatalf("requests per server: %d and %d", hits[0].Load(), hits[1].Load())
	}
	var names []string
	for _, b := range models.dispatch.usage() {
		names = append(names, b.Backend)
		if b.Fill != 2 {
			t.Fatalf("%s has fill %d, want 2", b.Backend, b.Fill)
		}
	}
	want := []string{"one@" + urls[0][len("http://"):], "one@" + urls[1][len("http://"):]}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("backends %v, want %v", names, want)
	}
}

func TestServerListsAreChecked(t *testing.T) {
	for name, body := range map[string]string{
		"both fields": `{"servers":[{"provider":"one","model":"one","baseUrl":"http://127.0.0.1:1/v1","baseUrls":["http://127.0.0.1:2/v1"]}]}`,
		"repeated":    `{"servers":[{"provider":"one","model":"one","baseUrls":["http://127.0.0.1:1/v1","http://127.0.0.1:1/v1/"]}]}`,
		"bad address": `{"servers":[{"provider":"one","model":"one","baseUrls":["http://127.0.0.1:1/v1","127.0.0.1:2"]}]}`,
		"empty list":  `{"servers":[{"provider":"one","model":"one","baseUrls":[]}]}`,
	} {
		if _, err := newGenerators(writeManifest(t, body), 4); err == nil {
			t.Errorf("%s: the manifest was accepted", name)
		}
	}
	models, err := newGenerators(writeManifest(t, `{"servers":[{"provider":"one","model":"one","baseUrl":"http://127.0.0.1:1/v1"}]}`), 4)
	if err != nil {
		t.Fatal(err)
	}
	// One server keeps the provider as the backend name, whatever the saved index.
	e, key, _, err := models.resolve(connection{Provider: "one", Model: "one", Server: 3})
	if err != nil || key != "one" || e.BaseURL != "http://127.0.0.1:1/v1" || models.pinServer("one") != 0 {
		t.Fatalf("single server: %v %q %q", err, key, e.BaseURL)
	}
	if _, _, _, err := models.resolve(connection{Provider: "one", Model: "one", Server: -1}); err == nil {
		t.Fatal("a negative server index was accepted")
	}
}
