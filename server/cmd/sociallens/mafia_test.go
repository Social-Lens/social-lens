package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func testMafiaConfig() config {
	return config{
		Mode: "demo", Seed: "go-mafia-fixture",
		MafiaConfig: MafiaConfig{
			RoleCounts:   map[string]int{"mafia": 1, "detective": 1, "doctor": 1, "villager": 2},
			OpeningPhase: "night", DayVoteThreshold: "half-alive",
			AllowVoteAbstention: enabled(), AllowSelfVoting: enabled(),
		},
	}
}

func TestMafiaFrozenSurveysResumeAfterVictory(t *testing.T) {
	dir := t.TempDir()
	runner, err := newScheduler(context.Background(), dir, "", "", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	id, err := runner.createKind("mafia", testMafiaConfig())
	if err != nil {
		t.Fatal(err)
	}
	entry := runner.runs[id]
	game := entry.state
	for i := 0; game.Winner == "" && i < 150; i++ {
		if err := game.step(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if game.Winner != "town" || game.Status == "completed" || game.Mafia.NextSurvey != 0 || len(game.Mafia.Jobs) == 0 {
		t.Fatalf("expected a town win with pending deferred surveys, got %s, %s", game.Winner, game.Status)
	}
	if !runner.publish(entry) {
		t.Fatal("could not save the gameplay boundary")
	}
	runner, err = newScheduler(context.Background(), dir, "", "", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err = runner.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	runner.workers.Wait()
	raw, active, ok := runner.get(id)
	if !ok || active {
		t.Fatal("completed recording is unavailable")
	}
	if err = json.Unmarshal(raw, &game); err != nil {
		t.Fatal(err)
	}
	if game.Status != "completed" || len(game.Mafia.Reports) != len(game.Mafia.Jobs) || len(game.Mafia.FailedReports) != 0 {
		t.Fatalf("unexpected deferred collection status %s (%d/%d)", game.Status, len(game.Mafia.Reports), len(game.Mafia.Jobs))
	}
	if len(game.Mafia.Inspections) != 1 || len(game.Mafia.Protections) != 1 || len(game.Mafia.Polls) == 0 {
		t.Fatal("the demo did not exercise night actions and polling")
	}
	// The state keeps a short entry per call. The full records are in the call log.
	logged, err := os.ReadFile(runner.logPath(id))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(logged), []byte("\n"))
	if len(game.Traces) != 0 || len(lines) != len(game.Calls) || len(lines) != game.CallCount {
		t.Fatalf("expected %d calls in the log and the state, got %d lines and %d entries", game.CallCount, len(lines), len(game.Calls))
	}
	opening := 0
	for i, call := range game.Calls {
		var tr trace
		record, err := readCall(runner.logPath(id), call.Offset, call.Length)
		if err != nil || !bytes.Equal(record, lines[i]) || json.Unmarshal(record, &tr) != nil || tr.ID != call.ID {
			t.Fatalf("call %s does not point at its own record: %v", call.ID, err)
		}
		if tr.Action.Type == "probe" && tr.Action.Checkpoint == "e1" {
			opening++
			if strings.Contains(tr.Prompt, "Town wins.") || strings.Contains(tr.Prompt, "inspection-result") || strings.Contains(tr.Prompt, "was eliminated.") {
				t.Fatal("opening survey saw a later event")
			}
		}
	}
	if opening == 0 {
		t.Fatal("no opening survey was recorded")
	}
	for i, report := range game.Mafia.Reports {
		if report.Job != i || game.Mafia.Jobs[i].Status != "done" {
			t.Fatalf("survey answer %d is out of order or unmarked", i)
		}
	}
	brier := game.mafiaMeasures()["brier"]
	if brier.Value == nil || brier.Denominator == 0 {
		t.Fatal("Town belief scores were missing")
	}
}

func TestMafiaNightAndBallotPrivacy(t *testing.T) {
	c := testMafiaConfig()
	c.MafiaConfig.RoleCounts = map[string]int{"mafia": 2, "detective": 1, "doctor": 1, "villager": 2}
	g, err := newMafia(c, "test rules")
	if err != nil {
		t.Fatal(err)
	}
	var mafias []player
	var doctor, detective player
	for _, p := range g.Players {
		switch p.Role {
		case "mafia":
			mafias = append(mafias, p)
		case "detective":
			detective = p
		case "doctor":
			doctor = p
		}
	}
	target := doctor.ID
	g.Mafia.Points = append(g.Mafia.Points, mafiaChoice{Player: mafias[0].ID, Target: &target})
	before, _ := g.mafiaTask(action{Type: "point", Player: mafias[1].ID}, mafias[1], nil)
	if strings.Contains(before, "mafia-points") {
		t.Fatal("mafia points were shared before reveal")
	}
	if err = g.mafiaResolve(action{Type: "reveal-mafia-points"}); err != nil {
		t.Fatal(err)
	}
	kill, _ := g.mafiaTask(action{Type: "kill", Player: mafias[1].ID}, mafias[1], nil)
	if !strings.Contains(kill, "mafia-points") {
		t.Fatal("mafia could not see the revealed preferences")
	}
	g.Mafia.NightVotes = append(g.Mafia.NightVotes, mafiaChoice{Player: mafias[0].ID, Target: &target})
	g.Mafia.Protections = append(g.Mafia.Protections, mafiaChoice{Player: doctor.ID, Target: &target})
	g.Mafia.Inspections = append(g.Mafia.Inspections, mafiaChoice{Player: detective.ID, Target: &mafias[0].ID})
	if err = g.mafiaResolve(action{Type: "resolve-night"}); err != nil {
		t.Fatal(err)
	}
	if !isAlive(doctor) {
		t.Fatal("doctor protection failed")
	}
	dayDoctor, _ := g.mafiaTask(action{Type: "speech", Player: doctor.ID}, doctor, nil)
	dayDetective, _ := g.mafiaTask(action{Type: "speech", Player: detective.ID}, detective, nil)
	if strings.Contains(dayDoctor, "mafia-points") || strings.Contains(dayDoctor, "inspection-result") || !strings.Contains(dayDetective, "inspection-result") {
		t.Fatal("private information visibility is wrong")
	}
	for _, job := range g.Mafia.Jobs {
		if job.TriggerType == "inspection-result" && job.Player != detective.ID {
			t.Fatal("private survey went to the wrong player")
		}
	}
}
