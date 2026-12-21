package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// One finished live game, saved by the scheduler, for checks on what is on disk.
func savedGame(t *testing.T) (*scheduler, string, game) {
	t.Helper()
	observed := &observedServer{seen: make(map[string]*observedModel)}
	server := httptest.NewServer(http.HandlerFunc(observed.handle))
	t.Cleanup(server.Close)
	models, _ := newGenerators("", 8)
	models.local["one"] = endpoint{Model: "one", BaseURL: server.URL}
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 1)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.createKind("mafia", liveMafia("one"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	raw, _, ok := s.get(id)
	var g game
	if !ok || json.Unmarshal(raw, &g) != nil || g.Status != "completed" {
		t.Fatalf("the game did not finish: %s %s", g.Status, g.Error)
	}
	return s, id, g
}

func TestScriptScoresMatchTheServer(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	s, id, g := savedGame(t)
	want := g.mafiaMeasures()
	for key, m := range want {
		if m.Denominator == 0 {
			t.Fatalf("the game scored nothing for %s, so the comparison would be empty", key)
		}
	}
	output, err := exec.Command(node, filepath.Join("..", "..", "..", "experiment", "scripts", "go-mafia-metrics.mjs"), filepath.Join(s.dir, id+".json")).Output()
	if err != nil {
		t.Fatalf("the metrics script failed: %v", err)
	}
	var report struct {
		Games []struct {
			ID       string             `json:"id"`
			Measures map[string]measure `json:"measures"`
			Surveys  struct {
				Captured, Answered, Open int
			} `json:"surveys"`
			Usage map[string]struct{ Calls, Surveys int } `json:"usage"`
		} `json:"games"`
	}
	if err = json.Unmarshal(output, &report); err != nil || len(report.Games) != 1 || report.Games[0].ID != id {
		t.Fatalf("unexpected script output: %v", err)
	}
	got := report.Games[0]
	for key, m := range want {
		other := got.Measures[key]
		if other.Denominator != m.Denominator || other.AvailableRows != m.AvailableRows || other.Value == nil || math.Abs(*other.Value-*m.Value) > 1e-12 {
			t.Fatalf("%s differs: server %+v, script %+v", key, m, other)
		}
	}
	if got.Surveys.Captured != len(g.Mafia.Jobs) || got.Surveys.Answered != len(g.Mafia.Reports) || got.Surveys.Open != 0 {
		t.Fatalf("the script counted surveys differently: %+v", got.Surveys)
	}
	if usage := got.Usage["one"]; usage.Calls != g.CallCount || usage.Surveys != len(g.Mafia.Reports) {
		t.Fatalf("the script counted calls differently: %+v", usage)
	}
}

// Games saved before the call log existed keep every call inline and track
// surveys with a single cursor. They must still open, and resume if unfinished.
func TestSingleFileGamesStillOpenAndResume(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	old := func(surveysAnswered int) *game {
		g, err := newMafia(testMafiaConfig(), "rules")
		if err != nil {
			t.Fatal(err)
		}
		for g.Status != "completed" && (g.Winner == "" || g.Mafia.NextSurvey < surveysAnswered) {
			if err = g.step(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
		// Remove what the old format did not have.
		for i := range g.Mafia.Jobs {
			g.Mafia.Jobs[i].Status = ""
		}
		for i := range g.Mafia.Reports {
			g.Mafia.Reports[i].Job = 0
			g.Mafia.Reports[i].Status = ""
		}
		raw, _ := json.Marshal(g)
		if err = os.WriteFile(filepath.Join(dir, g.ID+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		return g
	}
	unfinished, finished := old(7), old(1<<30)
	if unfinished.Status == "completed" || len(unfinished.Traces) == 0 || finished.Status != "completed" {
		t.Fatal("the fixtures are not in the expected states")
	}
	s, err := newScheduler(ctx, dir, "", "rules", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	a := &api{scheduler: s, token: "token"}
	get := func(path string, into any) int {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = "127.0.0.1:4175"
		response := httptest.NewRecorder()
		a.routes().ServeHTTP(response, request)
		if into != nil {
			_ = json.Unmarshal(response.Body.Bytes(), into)
		}
		return response.Code
	}
	// The finished game is untouched on disk and its inline calls can still be read.
	var call trace
	if get("/api/mafia/"+finished.ID+"/calls/c1", &call) != http.StatusOK || call.ID != "c1" || call.Prompt == "" {
		t.Fatal("could not read a call saved inline")
	}
	if _, err = os.Stat(s.logPath(finished.ID)); err == nil {
		t.Fatal("a finished single-file game should not get a call log")
	}
	// The unfinished game resumes: answered surveys are kept, the rest are collected,
	// and its calls move to a log.
	if err = s.start([]string{unfinished.ID}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	raw, _, _ := s.get(unfinished.ID)
	var g game
	if json.Unmarshal(raw, &g) != nil || g.Status != "completed" || g.FormatVersion != mafiaFormat {
		t.Fatalf("the single-file game did not finish: %s %s", g.Status, g.Error)
	}
	if len(g.Traces) != 0 || len(g.Calls) != g.CallCount || len(g.Mafia.Reports) != len(g.Mafia.Jobs) {
		t.Fatalf("expected every call in the log and every survey answered once: %d calls, %d of %d surveys", len(g.Calls), len(g.Mafia.Reports), len(g.Mafia.Jobs))
	}
	for i, report := range g.Mafia.Reports {
		if report.Job != i || g.Mafia.Jobs[i].Status != "done" {
			t.Fatalf("survey answer %d is out of place after the upgrade", i)
		}
	}
	if get("/api/mafia/"+g.ID+"/calls/c1", &call) != http.StatusOK || call.ID != "c1" || call.Prompt == "" {
		t.Fatal("could not read a call that moved to the log")
	}
}

func TestSavedGameIsServedFromItsFiles(t *testing.T) {
	s, id, g := savedGame(t)
	a := &api{scheduler: s, token: "token"}
	get := func(path string, into any) int {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = "127.0.0.1:4175"
		response := httptest.NewRecorder()
		a.routes().ServeHTTP(response, request)
		if into != nil && response.Code == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), into); err != nil {
				t.Fatalf("%s returned invalid JSON: %v", path, err)
			}
		}
		return response.Code
	}
	if s.runs[id].state != nil || s.runs[id].raw != nil {
		t.Fatal("the finished game is still held in memory")
	}
	var detail struct {
		Calls    []callSummary `json:"calls"`
		Traces   []trace       `json:"traces"`
		Analysis struct {
			Measures map[string]measure `json:"measures"`
		} `json:"analysis"`
	}
	if get("/api/mafia/"+id, &detail) != http.StatusOK || len(detail.Calls) != g.CallCount || len(detail.Traces) != 0 || detail.Analysis.Measures["brier"].Denominator == 0 {
		t.Fatalf("unexpected game detail: %d calls", len(detail.Calls))
	}
	var one trace
	if get("/api/mafia/"+id+"/calls/c1", &one) != http.StatusOK || one.ID != "c1" || one.Prompt == "" || one.RawOutput == "" {
		t.Fatalf("could not read a single call: %+v", one.ID)
	}
	if get("/api/mafia/"+id+"/calls/c0", nil) != http.StatusNotFound {
		t.Fatal("an unknown call should not be found")
	}
	var export struct {
		Game    string  `json:"game"`
		Run     game    `json:"run"`
		CallLog []trace `json:"callLog"`
	}
	if get("/api/mafia/"+id+"/export", &export) != http.StatusOK || export.Game != "mafia" || export.Run.ID != id || len(export.CallLog) != g.CallCount || export.CallLog[0].Prompt == "" {
		t.Fatalf("unexpected export: %d call records", len(export.CallLog))
	}
	var list struct {
		Runs []listing `json:"runs"`
	}
	if get("/api/mafia", &list) != http.StatusOK || len(list.Runs) != 1 || list.Runs[0].Status != "completed" || list.Runs[0].CallCount != g.CallCount {
		t.Fatalf("unexpected game list: %+v", list.Runs)
	}
	var usage struct {
		Backends []backendUsage `json:"backends"`
	}
	if get("/api/scheduler", &usage) != http.StatusOK || len(usage.Backends) != 1 || usage.Backends[0].Backend != "one" || usage.Backends[0].SurveysStarted != len(g.Mafia.Reports) {
		t.Fatalf("unexpected scheduler usage: %+v", usage.Backends)
	}
}
