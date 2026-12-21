package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeModels answers every request from its response schema, so a whole game can
// run offline. Every second statement yields to the first eligible player.
func fakeModels(t *testing.T) *generators {
	t.Helper()
	var mu sync.Mutex
	calls, statements := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Format struct {
				JSONSchema struct {
					Schema struct {
						Properties map[string]map[string]any `json:"properties"`
					} `json:"schema"`
				} `json:"json_schema"`
			} `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		props := body.Format.JSONSchema.Schema.Properties
		if len(props) == 0 {
			http.Error(w, "the request had no response schema", http.StatusBadRequest)
			return
		}
		options := func(field string) []any {
			spec := props[field]
			if variants, ok := spec["anyOf"].([]any); ok && len(variants) > 0 {
				spec, _ = variants[0].(map[string]any)
			}
			values, _ := spec["enum"].([]any)
			return values
		}
		mu.Lock()
		calls++
		out := map[string]any{}
		switch {
		case props["urgency"] != nil:
			out["urgency"] = 1 + calls%10
		case props["text"] != nil:
			statements++
			out["text"], out["intendedTarget"], out["yieldTo"] = fmt.Sprintf("Statement %d.", statements), nil, nil
			if targets := options("yieldTo"); statements%2 == 0 && len(targets) > 0 {
				out["yieldTo"] = targets[0]
			}
		case props["target"] != nil:
			if targets := options("target"); len(targets) > 0 {
				out["target"] = targets[0]
			} else {
				out["target"] = nil
			}
		}
		mu.Unlock()
		raw, _ := json.Marshal(out)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "fake", "model": "fake",
			"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{"content": string(raw)}}}})
	}))
	t.Cleanup(server.Close)
	manifest := filepath.Join(t.TempDir(), "models.json")
	body := fmt.Sprintf(`{"servers":[{"provider":"fake","model":"fake","baseUrl":%q,"concurrency":4}]}`, server.URL)
	if err := os.WriteFile(manifest, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	models, err := newGenerators(manifest, 4)
	if err != nil {
		t.Fatal(err)
	}
	return models
}

func TestMafiaPollsAndYieldsEveryDay(t *testing.T) {
	models := fakeModels(t)
	assignments := make(map[string]connection)
	for i := 1; i <= 7; i++ {
		assignments[fmt.Sprintf("p%d", i)] = connection{Provider: "fake", Mode: "api", Model: "fake"}
	}
	surveys := false
	// The discussion mode is left unset: polling with yielding must be the default.
	g, err := newMafia(config{Mode: "live", Seed: "every-day", Assignments: assignments, BeliefSurveys: &surveys,
		MafiaConfig: MafiaConfig{RoleCounts: map[string]int{"mafia": 2, "detective": 1, "doctor": 1, "villager": 3}}}, "rules")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5000 && g.Status != "completed"; i++ {
		if err = g.step(context.Background(), models); err != nil {
			t.Fatalf("%v (day %d, %d alive, %d calls)", err, g.Mafia.Day, len(g.mafiaLiving()), g.CallCount)
		}
	}
	if g.Status != "completed" {
		t.Fatal("the game did not finish")
	}
	type tally struct{ polls, turns, yields int }
	days := make(map[int]*tally)
	pollsSeen := make(map[[2]int]bool)
	turnsByPlayer := make(map[[2]any]int)
	for _, poll := range g.Mafia.Polls {
		if row := days[poll.Day]; row == nil {
			days[poll.Day] = &tally{}
		}
		if key := [2]int{poll.Day, poll.Poll}; !pollsSeen[key] {
			pollsSeen[key] = true
			days[poll.Day].polls++
		}
	}
	for _, turn := range g.Mafia.Turns {
		if days[turn.Day] == nil {
			days[turn.Day] = &tally{}
		}
		days[turn.Day].turns++
		if turn.YieldTo != "" {
			days[turn.Day].yields++
		}
		turnsByPlayer[[2]any{turn.Day, turn.Player}]++
		if turnsByPlayer[[2]any{turn.Day, turn.Player}] > mafiaTurnLimit {
			t.Fatalf("%s spoke more than %d times on day %d", turn.Player, mafiaTurnLimit, turn.Day)
		}
	}
	if len(days) < 3 {
		t.Fatalf("the game ended after %d days, too few to show every day polls", len(days))
	}
	for day := 1; day <= g.Mafia.Day; day++ {
		if row := days[day]; row == nil || row.polls == 0 || row.turns == 0 || row.yields == 0 {
			t.Fatalf("day %d needs polls, turns and yields, got %+v", day, row)
		}
	}
	if g.Config.DiscussionMode != "polling" {
		t.Fatalf("expected polling to be recorded, got %q", g.Config.DiscussionMode)
	}
}

func TestMafiaYieldPromptUsesTheJavaScriptWording(t *testing.T) {
	c := testMafiaConfig()
	c.OpeningPhase = "day"
	g, err := newMafia(c, "rules")
	if err != nil {
		t.Fatal(err)
	}
	if g.PromptVersion != mafiaPrompt || !g.native() {
		t.Fatalf("a new game must use %s, got %s", mafiaPrompt, g.PromptVersion)
	}
	first, second := g.Players[0], g.Players[1]
	speech, _ := g.mafiaTask(action{Type: "speech", Player: first.ID}, first, nil)
	for _, want := range []string{
		`"discussion":"Day 1 starts with a private urgency poll. A speaker may yield to one other eligible player only when directly asking that player a question`,
		"Do not yield merely to pass the turn or keep the discussion moving.",
		"Each player has three speaking turns, including declined turns.",
		"Yield to at most one other eligible player only if your message directly asks that player a question or requests a response to a specific point.",
		"Do not add a question or name a player just to pass the turn or keep the discussion moving.",
		"A declined turn counts toward your three-turn limit.",
		"Eligible yield targets: p2, p3, p4, p5.",
		"For every message, include intendedTarget with the player ID you are blaming or accusing. If the message assigns no blame, use null.",
		"This field is private research metadata and is not shown to other players. It does not cast a vote, request a reply, or change turn order.",
	} {
		if !strings.Contains(speech, want) {
			t.Fatalf("the speech prompt is missing %q:\n%s", want, speech)
		}
	}
	if strings.Contains(speech, "yielded this turn to you") {
		t.Fatal("a speech won in a poll was described as yielded")
	}
	g.Mafia.Turns = append(g.Mafia.Turns, mafiaTurn{Day: 1, Player: first.ID, YieldTo: second.ID, Spoke: true})
	if yielded, _ := g.mafiaTask(action{Type: "speech", Player: second.ID}, second, nil); !strings.Contains(yielded, "p1 yielded this turn to you.") ||
		!strings.Contains(yielded, "Eligible yield targets: p1, p3, p4, p5.") {
		t.Fatalf("the yielded speech prompt is wrong:\n%s", yielded)
	}
	urgency, _ := g.mafiaTask(action{Type: "urgency", Player: first.ID}, first, nil)
	if !strings.Contains(urgency, "The highest urgency gets one speaking turn; ties are chosen at random. Scores stay private.") {
		t.Fatalf("the urgency prompt is wrong:\n%s", urgency)
	}
	// Before the first day, the rules do not name a day.
	c.OpeningPhase = "night"
	night, err := newMafia(c, "rules")
	if err != nil {
		t.Fatal(err)
	}
	if prompt, _ := night.mafiaTask(action{Type: "protect", Player: first.ID}, night.Players[0], nil); !strings.Contains(prompt, `"discussion":"Each day starts with a private urgency poll.`) {
		t.Fatalf("the opening night prompt is wrong:\n%s", prompt)
	}
	// A game saved under the second version keeps its target sentence.
	g.PromptVersion = v2MafiaPrompt
	v2, _ := g.mafiaTask(action{Type: "speech", Player: first.ID}, first, nil)
	if !g.native() || !strings.Contains(v2, "Use intendedTarget for one other living player you cast doubt on, or null.") || strings.Contains(v2, "private research metadata") ||
		!strings.Contains(v2, "Eligible yield targets:") {
		t.Fatalf("the second prompt version changed:\n%s", v2)
	}
	// A game saved under the first version keeps its wording.
	g.PromptVersion = legacyMafiaPrompt
	old, _ := g.mafiaTask(action{Type: "speech", Player: first.ID}, first, nil)
	if !g.native() || strings.Contains(old, `"discussion":"`) || !strings.Contains(old, "Set yieldTo to one other eligible player or null. To decline, return an empty text with null targets.") {
		t.Fatalf("the first prompt version changed:\n%s", old)
	}
	if old, _ = g.mafiaTask(action{Type: "urgency", Player: first.ID}, first, nil); !strings.HasSuffix(old, "Return urgency as an integer from 1 to 10 indicating how urgently you want to speak, or null to abstain.") {
		t.Fatalf("the first urgency prompt changed:\n%s", old)
	}
}

func TestMafiaCallLimit(t *testing.T) {
	c := testMafiaConfig()
	g, err := newMafia(c, "rules")
	if err != nil {
		t.Fatal(err)
	}
	if g.Config.CallLimit != 4000 {
		t.Fatalf("expected a default limit of 4,000, got %d", g.Config.CallLimit)
	}
	c.CallLimit = 4001
	if _, err = newMafia(c, "rules"); err == nil {
		t.Fatal("a limit above 4,000 should be rejected")
	}
}

func TestMafiaVotingDefaultsMatchTheBenchmark(t *testing.T) {
	rules, err := loadRules(filepath.Join("..", "..", "..", "experiment", "prompts", "game-rules.md"))
	if err != nil {
		t.Fatal(err)
	}
	c := testMafiaConfig()
	c.DayVoteThreshold, c.AllowVoteAbstention, c.AllowSelfVoting = "", nil, nil
	g, err := newMafia(c, rules)
	if err != nil {
		t.Fatal(err)
	}
	if g.Config.DayVoteThreshold != "half-alive" || !g.Config.abstention() || !g.Config.selfVoting() {
		t.Fatalf("expected half-alive with abstention and self-voting, got %+v", g.Config.MafiaConfig)
	}
	// The players are told the rules the engine applies.
	for _, sentence := range []string{"at least half the living players' votes", "Players may abstain.", "including the voter"} {
		if !strings.Contains(g.Rules, sentence) {
			t.Fatalf("the rules shown to players are missing %q", sentence)
		}
	}
	saved, _ := json.Marshal(g.Config)
	if !strings.Contains(string(saved), `"allowVoteAbstention":true`) || !strings.Contains(string(saved), `"allowSelfVoting":true`) {
		t.Fatalf("a new game must record both settings: %s", saved)
	}
	// Each rule can still be turned off.
	off := false
	c.DayVoteThreshold, c.AllowVoteAbstention, c.AllowSelfVoting = "plurality", &off, &off
	if g, err = newMafia(c, rules); err != nil {
		t.Fatal(err)
	}
	if g.Config.DayVoteThreshold != "plurality" || g.Config.abstention() || g.Config.selfVoting() || strings.Contains(g.Rules, "Players may abstain.") {
		t.Fatalf("an explicit opt-out was ignored: %+v", g.Config.MafiaConfig)
	}
	// A game saved before these defaults left a setting out when it was off.
	var old config
	if err = json.Unmarshal([]byte(`{"dayVoteThreshold":"plurality"}`), &old); err != nil || old.abstention() || old.selfVoting() {
		t.Fatal("an older saved game must keep abstention and self-voting off")
	}
}

func TestMafiaOnlyPlaysPolling(t *testing.T) {
	base := testMafiaConfig()
	for _, mode := range []string{"scheduled", "day-one-urgency", "day-one-yield", "other"} {
		c := base
		c.DiscussionMode = mode
		if _, err := newMafia(c, "rules"); err == nil || !strings.Contains(err.Error(), "polling") {
			t.Fatalf("%q should be rejected, got %v", mode, err)
		}
	}
	for _, mode := range []string{"", "polling"} {
		c := base
		c.DiscussionMode, c.OpeningPhase = mode, "day"
		g, err := newMafia(c, "rules")
		if err != nil {
			t.Fatalf("%q should be accepted: %v", mode, err)
		}
		if g.Config.DiscussionMode != "polling" {
			t.Fatalf("%q should become polling, got %q", mode, g.Config.DiscussionMode)
		}
		if len(g.Queue) == 0 || g.Queue[0].Type != "start-discussion-poll" {
			t.Fatalf("day one should open with a poll, got %+v", g.Queue)
		}
	}
	// A game saved under a retired mode must stop instead of playing with new rules.
	g, err := newMafia(base, "rules")
	if err != nil {
		t.Fatal(err)
	}
	g.Config.DiscussionMode = "scheduled"
	if err = g.step(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "no longer plays") {
		t.Fatalf("expected a retired-mode error, got %v", err)
	}
}
