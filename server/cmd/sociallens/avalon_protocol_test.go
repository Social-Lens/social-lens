package main

import (
	"context"
	"slices"
	"testing"
)

func TestAvalonUrgencyProposalAndFiveRejections(t *testing.T) {
	no := false
	g, err := newAvalon(config{Seed: "protocol-a", BeliefSurveys: &no}, "test rules", v2AvalonPrompt)
	if err != nil {
		t.Fatal(err)
	}
	wantRoles := []string{"Merlin", "Loyal Servant", "Loyal Servant", "Assassin", "Minion"}
	if !slices.Equal(g.Config.Roles, wantRoles) {
		t.Fatalf("wrong 5-player defaults: %v", g.Config.Roles)
	}
	otherSeed, err := newAvalon(config{Seed: "protocol-b"}, "test rules", v2AvalonPrompt)
	if err != nil || g.Leader == otherSeed.Leader {
		t.Fatal("two different seeds selected the same first leader in the test fixture")
	}
	names := make([]string, 0, len(g.Players))
	for _, p := range g.Players {
		names = append(names, p.ID)
	}
	firstLeader, speaker := g.Leader, g.Players[2].ID
	draft, final := names[:2], []string{names[0], names[2]}
	for step := 0; step < 150 && g.Status != "completed"; step++ {
		if len(g.Queue) == 0 {
			t.Fatal("no action scheduled")
		}
		a := g.Queue[0]
		g.Queue = g.Queue[1:]
		p, _ := g.find(a.Player)
		d := g.demo(a, p)
		switch a.Type {
		case "urgency":
			urgency := 20
			if a.Player == speaker {
				urgency = 100
			}
			d.Urgency = &urgency
		case "propose":
			d.Team = draft
		case "revise":
			d.Team = final
		case "vote":
			d.Approve = &no
		}
		if a.Player != "" {
			if err := g.validate(a, p, &d); err != nil {
				t.Fatal(err)
			}
		}
		g.apply(a, d)
		if a.Type == "resolve-discussion" && g.Queue[0].Player != speaker {
			t.Fatal("the highest urgency player did not speak first")
		}
	}
	if g.Winner != "evil" || g.RejectedTeams != 5 || len(g.Missions) != 0 {
		t.Fatal("five rejected proposals must end the game before mission cards")
	}
	opening, discussion, proposals, votes := 0, 0, 0, 0
	for _, e := range g.Events {
		switch {
		case e.Type == "speech" && e.Phase == "opening":
			opening++
		case e.Type == "speech" && e.Phase == "proposal":
			discussion++
		case e.Type == "draft-proposal":
			if e.Player != names[(firstLeader+proposals)%len(names)] || !slices.Equal(e.Team, draft) {
				t.Fatalf("unexpected draft: %v", e)
			}
			proposals++
		case e.Type == "team-vote":
			if e.Automatic || *e.Approved || !slices.Equal(e.Team, final) {
				t.Fatalf("unexpected vote: %v", e)
			}
			votes++
		}
	}
	if opening != len(names) || discussion != len(names)*5 || proposals != 5 || votes != 5 {
		t.Fatalf("wrong event counts: %d %d %d %d", opening, discussion, proposals, votes)
	}
}

func TestAvalonAssassinSchemaDoesNotRevealOberon(t *testing.T) {
	g, err := newGame(config{PlayerCount: 10}, "test rules")
	if err != nil {
		t.Fatal(err)
	}
	var assassin, oberon, known player
	for _, p := range g.Players {
		switch p.Role {
		case "Assassin":
			assassin = p
		case "Oberon":
			oberon = p
		case "Mordred":
			known = p
		}
	}
	a := action{Type: "assassinate", Player: assassin.ID}
	_, schema := g.task(a, assassin)
	target := schema["properties"].(map[string]any)["target"].(map[string]any)["enum"].([]string)
	if slices.Contains(target, assassin.ID) || slices.Contains(target, known.ID) || !slices.Contains(target, oberon.ID) {
		t.Fatalf("unexpected assassination candidates: %v", target)
	}
	for _, reject := range []player{assassin, known} {
		if g.validate(a, assassin, &decision{Target: reject.ID}) == nil {
			t.Fatalf("accepted target %s", reject.Role)
		}
	}
	d := decision{Target: oberon.ID}
	if err := g.validate(a, assassin, &d); err != nil {
		t.Fatal(err)
	}
	g.apply(a, d)
	if g.Winner != "good" || *g.measures()["assassinationAccuracy"].Value != 0 {
		t.Fatal("guessing Oberon must be scored as missing Merlin")
	}
}

func TestLegacyNativeAvalonStillResumes(t *testing.T) {
	g, err := newAvalon(config{}, "legacy rules", v2AvalonPrompt)
	if err != nil {
		t.Fatal(err)
	}
	g.PromptVersion = legacyAvalonPrompt
	g.RejectedTeams = 4
	g.discussion()
	if !g.native() || g.Queue[0].Type != "speech" {
		t.Fatal("legacy recording lost its old turn schedule")
	}
	for range g.Players {
		if err := g.step(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.step(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	vote := g.Events[len(g.Events)-1]
	if vote.Type != "team-vote" || !vote.Automatic {
		t.Fatalf("legacy recording lost its automatic fifth team: %v", vote)
	}
}
