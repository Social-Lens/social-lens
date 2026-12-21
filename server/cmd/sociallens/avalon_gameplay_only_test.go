package main

import (
	"context"
	"testing"
)

// The operator can use Step through the winning action, preserving all frozen
// surveys without sending any, then explicitly use Play to collect them later.
func TestPollingStepsHoldSurveysUntilExplicitPlay(t *testing.T) {
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	s.surveysAfterGameplay = true
	id, err := s.create(config{Mode: "demo", Seed: "gameplay-only", PlayerCount: 9})
	if err != nil {
		t.Fatal(err)
	}
	for steps := 0; ; steps++ {
		g := loadedGame(t, s, id)
		if g.Winner != "" {
			break
		}
		if steps >= 2000 || g.Status == "paused" {
			t.Fatalf("gameplay stopped: %s %s", g.Status, g.Error)
		}
		if err := s.start([]string{id}, true); err != nil {
			t.Fatal(err)
		}
		s.workers.Wait()
		view, _ := s.activity(id)
		if view.Action != nil || view.Background {
			t.Fatal("completed Step must have no active action or background worker")
		}
	}
	g := loadedGame(t, s, id)
	if len(g.AvalonJobs) == 0 || len(g.Surveys) != 0 || g.Status == "completed" {
		t.Fatalf("surveys were lost or collected: %d jobs, %d answers, status %s", len(g.AvalonJobs), len(g.Surveys), g.Status)
	}
	for _, c := range g.Calls {
		if c.Action.Type == "survey" || c.Batch != "" {
			t.Fatal("Step submitted a survey before explicit collection")
		}
	}
	for _, job := range g.AvalonJobs {
		if job.Status != "" || job.Events < 1 || g.Events[job.Events-1].ID != job.Action.Checkpoint {
			t.Fatal("frozen survey checkpoint was not preserved")
		}
	}
	gameplayCalls, events := len(g.Calls), len(g.Events)
	if err := s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	g = loadedGame(t, s, id)
	if g.Status != "completed" || len(g.Surveys) != len(g.AvalonJobs) || len(g.SkippedSurveys) != 0 || len(g.Events) != events {
		t.Fatalf("explicit collection failed: status %s, %d/%d answers, error %s", g.Status, len(g.Surveys), len(g.AvalonJobs), g.Error)
	}
	for _, c := range g.Calls[gameplayCalls:] {
		if c.Action.Type != "survey" {
			t.Fatal("collection replayed gameplay")
		}
	}
}
