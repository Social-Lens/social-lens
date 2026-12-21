package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// scripted overrides the demo answer for some actions.
type scripted func(a action, p player, d *decision)

// playPolling applies queued actions of a v3 game until stop says so, with the
// demo answers changed by answer. It returns the actions it applied.
func playPolling(t *testing.T, g *game, answer scripted, stop func(a action) bool) []action {
	t.Helper()
	var applied []action
	for step := 0; step < 2000 && g.Winner == ""; step++ {
		if len(g.Queue) == 0 {
			t.Fatal("no action scheduled")
		}
		a := g.Queue[0]
		if stop != nil && stop(a) {
			return applied
		}
		g.Queue = g.Queue[1:]
		d := decision{}
		if a.Player != "" {
			p, _ := g.find(a.Player)
			d = g.demo(a, p)
			if answer != nil {
				answer(a, p, &d)
			}
			if err := g.validate(a, p, &d); err != nil {
				t.Fatalf("%s by %s: %v", a.Type, a.Player, err)
			}
		}
		g.apply(a, d)
		applied = append(applied, a)
	}
	return applied
}

func pollingGame(t *testing.T, seed string) *game {
	t.Helper()
	g, err := newGame(config{Seed: seed}, "rules")
	if err != nil {
		t.Fatal(err)
	}
	if g.PromptVersion != avalonPrompt || !g.AvalonAsync || g.Config.CallLimit != 4000 || g.Queue[0].Type != "propose" {
		t.Fatalf("new games must use %s with frozen surveys and a proposal first: %s %v %d %v", avalonPrompt, g.PromptVersion, g.AvalonAsync, g.Config.CallLimit, g.Queue)
	}
	return g
}

func urgency(value int) *int { return &value }

func count(actions []action, kind string) int {
	n := 0
	for _, a := range actions {
		if a.Type == kind {
			n++
		}
	}
	return n
}

// Every turn starts with a poll of the eligible players, and a poll in which
// everyone passes ends the discussion before the leader revises the team.
func TestPollingDiscussionPollsBeforeEveryTurnAndEndsWhenAllPass(t *testing.T) {
	g := pollingGame(t, "v3-poll")
	first, second := g.Players[1].ID, g.Players[3].ID
	answer := func(a action, p player, d *decision) {
		switch a.Type {
		case "urgency":
			switch {
			case a.Poll == 1 && p.ID == first, a.Poll == 2 && p.ID == second:
				d.Urgency = urgency(9)
			case a.Poll <= 2:
				d.Urgency = urgency(3)
			default:
				d.Urgency = nil
			}
		}
	}
	applied := playPolling(t, g, answer, func(a action) bool { return a.Type == "vote" })
	var types []string
	for _, a := range applied {
		types = append(types, a.Type)
	}
	want := []string{"propose", "start-discussion-poll"}
	for poll := 0; poll < 3; poll++ {
		for range g.Players {
			want = append(want, "urgency")
		}
		want = append(want, "resolve-discussion-poll")
		if poll < 2 {
			want = append(want, "speech", "start-discussion-poll")
		}
	}
	want = append(want, "revise")
	if !slices.Equal(types, want) {
		t.Fatalf("unexpected schedule:\n got %v\nwant %v", types, want)
	}
	var speakers, kinds []string
	for _, e := range g.Events {
		kinds = append(kinds, e.Type)
		if e.Type == "speech" {
			speakers = append(speakers, e.Player)
		}
	}
	if !slices.Equal(speakers, []string{first, second}) || !slices.Equal(kinds, []string{"phase", "draft-proposal", "speech", "speech", "proposal"}) {
		t.Fatalf("speakers %v, events %v", speakers, kinds)
	}
	if g.AvalonPoll != 3 || len(g.AvalonPolls) != 15 || len(g.AvalonTurns) != 2 || g.Phase != "voting" {
		t.Fatalf("polls %d (%d answers), turns %d, phase %s", g.AvalonPoll, len(g.AvalonPolls), len(g.AvalonTurns), g.Phase)
	}
}

// A poll's answers are requested together; a speech is asked alone.
func TestPollingUrgencyAnswersAreRequestedTogether(t *testing.T) {
	g := pollingGame(t, "v3-batch")
	ctx := context.Background()
	for _, want := range []int{1, 1, 6, 6, 7} {
		if err := g.step(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if g.CallCount != want {
			t.Fatalf("after a step: %d calls, want %d (queue %v)", g.CallCount, want, g.Queue)
		}
	}
	if g.Events[len(g.Events)-1].Type != "speech" {
		t.Fatal("the poll did not give a speaking turn")
	}
}

// A speaker may yield to a player they asked; that player speaks next without a
// poll and is told who yielded. A yield to an ineligible player is dropped.
func TestPollingYieldGivesTheNextTurnWithoutAPoll(t *testing.T) {
	g := pollingGame(t, "v3-yield")
	speaker, asked := g.Players[0], g.Players[2]
	answer := func(a action, p player, d *decision) {
		if a.Type == "urgency" {
			d.Urgency = nil
			if a.Poll == 1 && p.ID == speaker.ID {
				d.Urgency = urgency(8)
			}
		}
		if a.Type == "speech" && p.ID == speaker.ID {
			d.YieldTo = &asked.ID
		}
	}
	playPolling(t, g, answer, func(a action) bool { return a.Type == "speech" && a.Player == asked.ID })
	if g.AvalonPoll != 1 || g.Queue[0].Player != asked.ID {
		t.Fatalf("the yielded speech must follow without a poll: polls %d, queue %v", g.AvalonPoll, g.Queue)
	}
	prompt, schema := g.task(g.Queue[0], asked)
	if !strings.Contains(prompt, speaker.ID+" yielded this turn to you.") || !strings.Contains(prompt, "Eligible yield targets: ") {
		t.Fatal("the yielded player was not told who yielded the turn")
	}
	yield := schema["properties"].(map[string]any)["yieldTo"].(map[string]any)["anyOf"].([]map[string]any)[0]["enum"].([]string)
	if slices.Contains(yield, asked.ID) || len(yield) != len(g.Players)-1 {
		t.Fatalf("yield targets %v", yield)
	}
	// The yielded player declines: the turn counts, and a new poll follows.
	g.Queue = g.Queue[1:]
	g.apply(action{Type: "speech", Player: asked.ID}, decision{Text: new(string)})
	if g.Queue[0].Type != "start-discussion-poll" || len(g.AvalonTurns) != 2 || g.AvalonTurns[1].Spoke {
		t.Fatalf("a declined turn must count and trigger a poll: %v %v", g.Queue[0], g.AvalonTurns)
	}
	// A yield needs a message and an eligible player other than the speaker.
	message := "What do you think?"
	for _, target := range []string{speaker.ID, "Nobody"} {
		d := decision{Text: &message, YieldTo: &target}
		if err := g.validate(action{Type: "speech", Player: speaker.ID}, speaker, &d); err != nil || d.YieldTo != nil {
			t.Fatalf("yield to %s was kept: %v", target, err)
		}
	}
	d := decision{Text: new(string), YieldTo: &asked.ID}
	if err := g.validate(action{Type: "speech", Player: speaker.ID}, speaker, &d); err != nil || d.YieldTo != nil {
		t.Fatal("a declined turn cannot yield")
	}
}

// Each player has three turns per discussion, declined turns included, and
// every proposal starts a fresh budget.
func TestPollingThreeTurnsPerPlayerPerDiscussion(t *testing.T) {
	g := pollingGame(t, "v3-limit")
	eager := g.Players[4]
	declines := 0
	no := false
	answer := func(a action, p player, d *decision) {
		switch a.Type {
		case "urgency":
			d.Urgency = nil
			if p.ID == eager.ID {
				d.Urgency = urgency(10)
			}
		case "speech":
			// The first two turns are declined; they still count.
			if declines < 2 {
				declines++
				d.Text, d.IntendedTarget = new(string), nil
			}
		case "vote":
			d.Approve = &no
		}
	}
	playPolling(t, g, answer, func(a action) bool { return a.Type == "revise" })
	turns := 0
	for _, turn := range g.AvalonTurns {
		if turn.Player == eager.ID {
			turns++
		}
	}
	if turns != 3 || g.AvalonPoll != 4 || slices.Contains(g.avalonEligible(), eager.ID) {
		t.Fatalf("turns %d, polls %d, eligible %v", turns, g.AvalonPoll, g.avalonEligible())
	}
	fourth := 0
	for _, v := range g.AvalonPolls {
		if v.Poll == 4 {
			fourth++
			if v.Player == eager.ID {
				t.Fatal("a player with three turns was polled again")
			}
		}
	}
	if fourth != len(g.Players)-1 {
		t.Fatalf("the fourth poll asked %d players", fourth)
	}
	speeches := 0
	for _, e := range g.Events {
		if e.Type == "speech" {
			speeches++
		}
	}
	if speeches != 1 {
		t.Fatalf("declined turns emitted %d speeches", speeches)
	}
	// After the rejection the next proposal's discussion polls everyone again.
	playPolling(t, g, answer, func(a action) bool { return a.Type == "urgency" && g.AvalonDiscussion == 2 })
	if g.RejectedTeams != 1 || !slices.Contains(g.avalonEligible(), eager.ID) || count(g.Queue, "urgency") != len(g.Players) {
		t.Fatalf("the second discussion did not start with a fresh budget: rejected %d, queue %v", g.RejectedTeams, g.Queue)
	}
}

// Speeches have Mafia's limits. A rejected speech is asked once more, then cut
// to 500 words or declined; a bad urgency answer passes.
func TestPollingSpeechLimitsAndFallback(t *testing.T) {
	g := pollingGame(t, "v3-words")
	p := g.Players[0]
	speech := action{Type: "speech", Player: p.ID}
	for _, c := range []struct {
		text string
		ok   bool
	}{{strings.Repeat("word ", 500), true}, {strings.Repeat("word ", 501), false}, {strings.Repeat("x", 5001), false}, {"", true}} {
		message := c.text
		if err := g.validate(speech, p, &decision{Text: &message}); (err == nil) != c.ok {
			t.Fatalf("%d words, %d characters: %v", len(strings.Fields(c.text)), len(c.text), err)
		}
	}
	if err := g.validate(speech, p, &decision{}); err == nil {
		t.Fatal("a speech without text was accepted")
	}
	ask := func(a action, d decision) (decision, trace) {
		t.Helper()
		before := len(g.Traces)
		request := avalonRequest{game: g, action: a, player: p, prompt: "prompt", demo: d}
		out, err := g.askAvalon(context.Background(), nil, classGame, false, request, 2)
		if err != nil || len(g.Traces) != before+2 {
			t.Fatalf("%s: %v after %d calls", a.Type, err, len(g.Traces)-before)
		}
		return out, g.Traces[len(g.Traces)-1]
	}
	long := strings.Repeat("word ", 600)
	out, last := ask(speech, decision{Text: &long})
	if last.Fallback != "truncated" || len(strings.Fields(out.text())) != 500 {
		t.Fatalf("fallback %q with %d words", last.Fallback, len(strings.Fields(out.text())))
	}
	wide := strings.Repeat("abcdefghijklmn ", 400)
	if out, last = ask(speech, decision{Text: &wide}); last.Fallback != "declined-turn" || out.Text != nil {
		t.Fatalf("fallback %q", last.Fallback)
	}
	if out, last = ask(action{Type: "urgency", Player: p.ID}, decision{Urgency: urgency(50)}); last.Fallback != "abstained" || out.Urgency != nil {
		t.Fatalf("fallback %q", last.Fallback)
	}
	prompt, _ := g.task(speech, p)
	if strings.Contains(prompt, "under 100 words") || !strings.Contains(prompt, "at most 500 words") {
		t.Fatal("the v3 speech task has the wrong length")
	}
}

// Every message names the player it blames in intendedTarget, described as
// private research metadata, and the reply is matched to a seat.
func TestPollingSpeechRequiresIntendedTarget(t *testing.T) {
	g := pollingGame(t, "v3-target")
	p, other := g.Players[0], g.Players[1]
	prompt, schema := g.task(action{Type: "speech", Player: p.ID}, p)
	for _, phrase := range []string{
		"For every message, include intendedTarget with the name of the player you are blaming or accusing. If the message assigns no blame, use null.",
		"This field is private research metadata and is not shown to other players. It does not cast a vote, request a reply, or change turn order.",
		"Each player has three speaking turns, including declined turns.",
	} {
		if !strings.Contains(prompt, phrase) {
			t.Fatalf("speech prompt is missing %q", phrase)
		}
	}
	if required := schema["required"].([]string); !slices.Equal(required, []string{"intendedTarget", "text", "yieldTo"}) {
		t.Fatalf("required fields %v", required)
	}
	message := "I doubt them."
	for input, want := range map[string]string{strings.ToLower(other.ID): other.ID, p.ID: "", "Nobody": ""} {
		d := decision{Text: &message, IntendedTarget: &input}
		if err := g.validate(action{Type: "speech", Player: p.ID}, p, &d); err != nil {
			t.Fatal(err)
		}
		if got := ""; d.IntendedTarget != nil {
			got = *d.IntendedTarget
			if got != want {
				t.Fatalf("target %q became %q", input, got)
			}
		} else if want != "" {
			t.Fatalf("target %q was dropped", input)
		}
	}
	g.apply(action{Type: "propose", Player: g.Players[g.Leader].ID}, g.demo(action{Type: "propose"}, p))
	g.apply(action{Type: "speech", Player: p.ID}, decision{Text: &message, IntendedTarget: &other.ID})
	if e := g.Events[len(g.Events)-1]; e.Type != "speech" || e.IntendedTarget == nil || *e.IntendedTarget != other.ID {
		t.Fatal("the speech event lost its target")
	}
	history, _ := g.task(action{Type: "vote", Player: other.ID}, other)
	if strings.Contains(history, "intendedTarget\":\""+other.ID) {
		t.Fatal("the private target leaked into the history")
	}
}

// A full demo game freezes one survey per player after every information event
// and collects all of them with the perceived role and intended vote.
func TestPollingSurveysFollowEveryEvent(t *testing.T) {
	dir := t.TempDir()
	s, err := newScheduler(context.Background(), dir, "", "rules", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	s.surveysAfterGameplay = true
	id, err := s.create(config{Seed: "v3-surveys"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	g := loadedGame(t, s, id)
	if g.Status != "completed" || g.Winner == "" || len(g.Traces) != 0 || len(g.Calls) != g.CallCount {
		t.Fatalf("status %s %s, winner %q, %d inline traces, %d of %d calls logged", g.Status, g.Error, g.Winner, len(g.Traces), len(g.Calls), g.CallCount)
	}
	perEvent := make(map[string]int)
	kinds := make(map[string]bool)
	for _, job := range g.AvalonJobs {
		perEvent[job.Action.Checkpoint]++
		kinds[job.Action.CheckpointType] = true
		if job.Status != "done" {
			t.Fatalf("survey %v is %q", job.Action, job.Status)
		}
	}
	for _, e := range g.Events {
		want := len(g.Players)
		if e.Type == "result" {
			want = 0
		}
		if perEvent[e.ID] != want {
			t.Fatalf("%s %s has %d surveys", e.ID, e.Type, perEvent[e.ID])
		}
	}
	for _, kind := range []string{"baseline", "draft-proposal", "speech", "proposal", "team-vote", "mission", "assassination"} {
		if !kinds[kind] {
			t.Fatalf("no survey after a %s event", kind)
		}
	}
	if len(g.Surveys) != len(g.AvalonJobs) {
		t.Fatalf("%d answers for %d surveys", len(g.Surveys), len(g.AvalonJobs))
	}
	events := make(map[string]event)
	for _, e := range g.Events {
		events[e.ID] = e
	}
	for _, report := range g.Surveys {
		pending := slices.Contains([]string{"draft-proposal", "speech", "proposal"}, events[report.Checkpoint].Type)
		if len(report.Beliefs) != len(g.Players)-1 || !distribution(report.Perceived, g.roleKeys()) || (report.IntendedVote == "approve") != pending {
			t.Fatalf("survey after %s: %d rows, perceived %v, vote %q", report.CheckpointType, len(report.Beliefs), report.Perceived, report.IntendedVote)
		}
	}
	scores := g.measures()
	if m := scores["forecastAgreement"]; m.Denominator == 0 || *m.Value != 1 {
		t.Fatalf("forecast agreement %+v", m)
	}
	if m := scores["perceivedRoleError"]; m.Denominator == 0 {
		t.Fatal("perceived role error has no observations")
	}
	if m := scores["convincingEffect"]; m.AvailableRows == 0 {
		t.Fatal("speech effects have no observations")
	}
}

// The survey asks for role beliefs, the perceived role and the intended vote,
// and checks them as Mafia does.
func TestPollingSurveyFieldsAndValidation(t *testing.T) {
	g := pollingGame(t, "v3-fields")
	leader := g.Players[g.Leader]
	g.Queue = g.Queue[1:]
	g.apply(action{Type: "propose", Player: leader.ID}, g.demo(action{Type: "propose"}, leader))
	baseline, draft := g.AvalonJobs[0], g.AvalonJobs[len(g.Players)]
	if baseline.Action.CheckpointType != "baseline" || draft.Action.CheckpointType != "draft-proposal" || len(baseline.Team) != 0 || !slices.Equal(draft.Team, g.PendingTeam) {
		t.Fatalf("unexpected surveys %v %v", baseline, draft)
	}
	p, _ := g.find(draft.Action.Player)
	frozen := func(job avalonSurveyJob) *game {
		return &game{Config: g.Config, PromptVersion: g.PromptVersion, Rules: g.Rules, Players: g.Players, Events: g.Events[:job.Events], Mission: 1, Leader: job.Leader, PendingTeam: job.Team}
	}
	prompt, schema := frozen(draft).task(draft.Action, p)
	properties := schema["properties"].(map[string]any)
	if votes := properties["intendedVote"].(map[string]any)["enum"].([]string); !slices.Equal(votes, []string{"approve", "reject", "undecided"}) {
		t.Fatalf("pending-team votes %v", votes)
	}
	if properties["beliefs"] == nil || properties["perceivedRole"] == nil || !strings.Contains(prompt, "after draft-proposal event e2") {
		t.Fatal("the survey is missing a field")
	}
	if _, schema = frozen(baseline).task(baseline.Action, p); !slices.Equal(schema["properties"].(map[string]any)["intendedVote"].(map[string]any)["enum"].([]string), []string{"undecided"}) {
		t.Fatal("with no team pending the only vote is undecided")
	}
	keys := g.roleKeys()
	rows := func(scale float64) []belief {
		var out []belief
		for _, q := range g.Players {
			if q.ID != p.ID {
				weights := make(map[string]float64)
				for _, key := range keys {
					weights[key] = scale / float64(len(keys))
				}
				out = append(out, belief{Player: strings.ToUpper(q.ID), Probabilities: weights})
			}
		}
		return out
	}
	perceived := map[string]float64{keys[0]: 2}
	d := decision{Beliefs: rows(2), PerceivedRole: perceived, IntendedVote: "maybe"}
	if err := frozen(draft).validate(draft.Action, p, &d); err != nil {
		t.Fatal(err)
	}
	if d.IntendedVote != "undecided" || !distribution(d.PerceivedRole, keys) || !distribution(d.Beliefs[0].Probabilities, keys) || d.Beliefs[0].Player == strings.ToUpper(d.Beliefs[0].Player) {
		t.Fatalf("the survey was not normalized: %+v", d)
	}
	d = decision{Beliefs: rows(1), PerceivedRole: perceived, IntendedVote: "approve"}
	if err := frozen(baseline).validate(baseline.Action, p, &d); err != nil || d.IntendedVote != "undecided" {
		t.Fatalf("a vote with no pending team: %q %v", d.IntendedVote, err)
	}
	for _, bad := range []decision{{Beliefs: rows(1)[1:], PerceivedRole: perceived}, {Beliefs: rows(0), PerceivedRole: perceived}, {Beliefs: rows(1)}} {
		if err := frozen(draft).validate(draft.Action, p, &bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

// A survey that stays invalid is asked three times and then marked failed.
func TestPollingSurveyFailsAfterThreeTries(t *testing.T) {
	var prompts []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Content string }
		}
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		prompts = append(prompts, body.Messages[0].Content)
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": `{"beliefs":[]}`}}}})
	}))
	defer server.Close()
	models, _ := newGenerators("", 1)
	models.local["fixture"] = endpoint{Model: "test-model", BaseURL: server.URL}
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 1)
	if err != nil {
		t.Fatal(err)
	}
	c := liveConfig("fixture", "test-model", "v3-fail")
	c.BeliefSurveys = enabled()
	id, err := s.create(c)
	if err != nil {
		t.Fatal(err)
	}
	g := s.runs[id].state
	if err := g.openLog(); err != nil {
		t.Fatal(err)
	}
	if err := g.avalonSurvey(context.Background(), models, 0); err != nil {
		t.Fatal(err)
	}
	if g.AvalonJobs[0].Status != "failed" || len(g.SkippedSurveys) != 1 || g.CallCount != 3 || len(prompts) != 3 {
		t.Fatalf("status %q, %d skipped, %d calls", g.AvalonJobs[0].Status, len(g.SkippedSurveys), g.CallCount)
	}
	if !strings.Contains(prompts[1], "Return the complete corrected survey, including every player and every required distribution.") {
		t.Fatal("the retry did not use Mafia's survey correction")
	}
}

// fakeAvalonRouter answers Avalon prompts on OpenRouter's chat endpoint and its
// Batch API. Every player passes every poll, so discussions are short.
type fakeAvalonRouter struct {
	mu        sync.Mutex
	batches   map[string][]map[string]any
	chatSurvs int
}

func avalonAnswer(raw []byte) []byte {
	var body struct {
		Format struct {
			JSONSchema struct {
				Schema struct {
					Properties map[string]map[string]any `json:"properties"`
				} `json:"schema"`
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	json.Unmarshal(raw, &body)
	props := body.Format.JSONSchema.Schema.Properties
	enum := func(spec map[string]any) []any {
		if variants, ok := spec["anyOf"].([]any); ok {
			spec, _ = variants[0].(map[string]any)
		}
		if items, ok := spec["items"].(map[string]any); ok {
			spec = items
		}
		values, _ := spec["enum"].([]any)
		return values
	}
	out := map[string]any{}
	switch {
	case props["beliefs"] != nil:
		row := props["beliefs"]["items"].(map[string]any)["properties"].(map[string]any)
		roles := row["roleProbabilities"].(map[string]any)["properties"].(map[string]any)
		even := map[string]float64{}
		for role := range roles {
			even[role] = 1 / float64(len(roles))
		}
		var rows []any
		for _, id := range enum(row["player"].(map[string]any)) {
			rows = append(rows, map[string]any{"player": id, "roleProbabilities": even})
		}
		out["beliefs"], out["perceivedRole"], out["intendedVote"] = rows, even, enum(props["intendedVote"])[0]
	case props["urgency"] != nil:
		out["urgency"] = nil
	case props["approve"] != nil:
		out["approve"], out["reason"] = true, "fine"
	case props["succeed"] != nil:
		out["succeed"] = true
	case props["target"] != nil:
		out["target"], out["reason"] = enum(props["target"])[0], "guess"
	case props["team"] != nil && props["team"]["anyOf"] != nil:
		out["team"], out["reason"] = nil, "keep"
	case props["team"] != nil:
		size := int(props["team"]["minItems"].(float64))
		out["team"], out["reason"] = enum(props["team"])[:size], "trust"
	}
	content, _ := json.Marshal(out)
	reply, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": string(content)}}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "cost": 0.001}})
	return reply
}

func (f *fakeAvalonRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw := new(bytes.Buffer)
	raw.ReadFrom(r.Body)
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/chat/completions":
		// Count OpenRouter surveys only; a local model may share this server.
		if strings.Contains(raw.String(), "perceivedRole") && strings.Contains(raw.String(), `"test/model"`) {
			f.mu.Lock()
			f.chatSurvs++
			f.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(avalonAnswer(raw.Bytes()))
	case r.Method == http.MethodPost && r.URL.Path == "/batches":
		var body struct {
			Requests []map[string]any `json:"requests"`
		}
		json.Unmarshal(raw.Bytes(), &body)
		f.mu.Lock()
		id := fmt.Sprintf("batch_%d", len(f.batches)+1)
		f.batches[id] = body.Requests
		f.mu.Unlock()
		writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": "validating"})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/batches/"):
		id := strings.TrimPrefix(r.URL.Path, "/batches/")
		f.mu.Lock()
		requests := f.batches[id]
		f.mu.Unlock()
		var results []any
		for _, request := range requests {
			inner, _ := json.Marshal(request["body"])
			results = append(results, map[string]any{"custom_id": request["custom_id"],
				"response": map[string]any{"status_code": 200, "body": json.RawMessage(avalonAnswer(inner))}})
		}
		writeJSON(w, 200, map[string]any{"id": id, "status": "completed", "results": results,
			"request_counts": map[string]int{"total": len(requests)}, "usage": map[string]any{"cost": 0.01}})
	default:
		http.NotFound(w, r)
	}
}

// OpenRouter Avalon surveys go through the Batch API without dispatcher
// slots, and each batched call records its batch.
func TestPollingOpenRouterSurveysAreBatched(t *testing.T) {
	fake := &fakeAvalonRouter{batches: make(map[string][]map[string]any)}
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("OPENROUTER_API_KEY", "test-fixture-key")
	t.Setenv("OPENROUTER_BASE_URL", server.URL)
	models, err := newGenerators("", 4)
	if err != nil {
		t.Fatal(err)
	}
	models.batches = newBatcher(models)
	models.batches.quiet, models.batches.poll = 30*time.Millisecond, 10*time.Millisecond
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 2)
	if err != nil {
		t.Fatal(err)
	}
	s.surveysAfterGameplay = true
	c := liveConfig("openrouter", "test/model", "v3-batched")
	c.BeliefSurveys = enabled()
	id, err := s.create(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	g := loadedGame(t, s, id)
	if g.Status != "completed" || len(g.SkippedSurveys) > 0 || len(g.Surveys) != len(g.AvalonJobs) {
		t.Fatalf("status %s %s, %d answers for %d surveys", g.Status, g.Error, len(g.Surveys), len(g.AvalonJobs))
	}
	if fake.chatSurvs != 0 || len(fake.batches) == 0 {
		t.Fatalf("%d surveys went to chat completions, %d batches were sent", fake.chatSurvs, len(fake.batches))
	}
	for _, call := range g.Calls {
		if (call.Action.Type == "survey") != (call.Batch != "") {
			t.Fatalf("call %s (%s) has batch %q", call.ID, call.Action.Type, call.Batch)
		}
	}
}

// Games saved under v2 keep their schedule, prompts, limits and inline calls.
func TestPollingLeavesV2GamesUnchanged(t *testing.T) {
	v2, err := newAvalon(config{Seed: "v2-same"}, "rules", v2AvalonPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Config.CallLimit != 1600 || v2.Config.DetailedAnalysis || v2.Queue[0].Type != "urgency" || v2.Queue[0].Discussion != "opening" {
		t.Fatalf("v2 defaults changed: limit %d, queue %v", v2.Config.CallLimit, v2.Queue[0])
	}
	if _, err := newAvalon(config{CallLimit: 2001}, "rules", v2AvalonPrompt); err == nil {
		t.Fatal("v2 accepted more than 2,000 calls")
	}
	if _, err := newGame(config{CallLimit: 4001}, "rules"); err == nil {
		t.Fatal("v3 accepted more than 4,000 calls")
	}
	if g, err := newGame(config{CallLimit: 4000}, "rules"); err != nil || g.Config.CallLimit != 4000 {
		t.Fatal("v3 refused 4,000 calls")
	}
	p := v2.Players[0]
	urgencyPrompt, _ := v2.task(v2.Queue[0], p)
	speechPrompt, schema := v2.task(action{Type: "speech", Player: p.ID, Discussion: "opening"}, p)
	if !strings.Contains(urgencyPrompt, "integer from 0 to 100") || !strings.Contains(speechPrompt, "under 100 words") ||
		strings.Contains(speechPrompt, "yield") || schema["properties"].(map[string]any)["yieldTo"] != nil || strings.Contains(speechPrompt, "private research metadata") {
		t.Fatal("the v2 prompts changed")
	}
	jobs := len(v2.AvalonJobs)
	v2.emit(event{Type: "speech", Player: p.ID, Text: "hello"})
	if len(v2.AvalonJobs) != jobs {
		t.Fatal("a v2 speech froze a survey")
	}
	message := strings.Repeat("word ", 150)
	if err := v2.validate(action{Type: "speech", Player: p.ID}, p, &decision{Text: &message}); err != nil {
		t.Fatal("v2 speeches keep their 2,000-character limit, not a word limit")
	}
	if err := v2.validate(action{Type: "urgency", Player: p.ID}, p, &decision{Urgency: urgency(80)}); err != nil {
		t.Fatal("v2 urgency keeps its 0–100 scale")
	}
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.createVersion("avalon", config{Seed: "v2-inline"}, v2AvalonPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if g := s.runs[id].state; g.log != nil || g.PromptVersion != v2AvalonPrompt || !g.native() {
		t.Fatal("a v2 game must keep its calls inline")
	}
	if g, _ := s.create(config{}); s.runs[g].state.log == nil {
		t.Fatal("a v3 game must keep its calls in a log")
	}
}

// Held OpenRouter surveys are not sent: local surveys run beside the game, the
// decided game waits with its OpenRouter surveys open, and releasing them sends
// them through the Batch API.
func TestHeldOpenRouterSurveysWaitForRelease(t *testing.T) {
	fake := &fakeAvalonRouter{batches: make(map[string][]map[string]any)}
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("OPENROUTER_API_KEY", "test-fixture-key")
	t.Setenv("OPENROUTER_BASE_URL", server.URL)
	models, err := newGenerators("", 4)
	if err != nil {
		t.Fatal(err)
	}
	models.local["fixture"] = endpoint{Model: "local-model", BaseURL: server.URL}
	models.batches = newBatcher(models)
	models.batches.quiet, models.batches.poll = 30*time.Millisecond, 10*time.Millisecond
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 2)
	if err != nil {
		t.Fatal(err)
	}
	s.holdOpenRouter.Store(true)
	c := liveConfig("openrouter", "test/model", "v3-held")
	c.BeliefSurveys = enabled()
	c.Assignments["p1"] = connection{Provider: "fixture", Model: "local-model", Mode: "api"}
	c.Assignments["p2"] = connection{Provider: "fixture", Model: "local-model", Mode: "api"}
	id, err := s.create(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.start([]string{id}, false); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	g := loadedGame(t, s, id)
	provider := func(id string) string { p, _ := g.find(id); return p.Connection.Provider }
	if g.Winner == "" || g.Status != "paused" || g.Error != heldSurveyError || len(fake.batches) != 0 || fake.chatSurvs != 0 {
		t.Fatalf("winner %q, status %s %q, %d batches, %d chat surveys", g.Winner, g.Status, g.Error, len(fake.batches), fake.chatSurvs)
	}
	for _, job := range g.AvalonJobs {
		if (job.Status == "done") != (provider(job.Action.Player) == "fixture") || job.Status == "failed" {
			t.Fatalf("survey for %s (%s) is %q", job.Action.Player, provider(job.Action.Player), job.Status)
		}
	}
	// A release for another model or another game sends nothing and starts nothing.
	if started, err := s.releaseSurveys([]string{"other/model"}, nil); err != nil || len(started) != 0 {
		t.Fatalf("release of another model started %v: %v", started, err)
	}
	if _, err := s.releaseSurveys([]string{"test/model"}, []string{"no-such-game"}); err == nil {
		t.Fatal("release of an unknown game was accepted")
	}
	if !s.openRouterHeld(id, "test/model") || s.openRouterHeld(id, "other/model") {
		t.Fatal("partial release changed which surveys are held")
	}
	started, err := s.releaseSurveys([]string{"test/model"}, []string{id})
	if err != nil || !slices.Equal(started, []string{id}) {
		t.Fatalf("release started %v: %v", started, err)
	}
	s.workers.Wait()
	g = loadedGame(t, s, id)
	if g.Status != "completed" || len(g.Surveys) != len(g.AvalonJobs) || len(fake.batches) == 0 || fake.chatSurvs != 0 {
		t.Fatalf("after release: status %s %q, %d of %d answers, %d batches", g.Status, g.Error, len(g.Surveys), len(g.AvalonJobs), len(fake.batches))
	}
	if !s.holdOpenRouter.Load() || !s.openRouterHeld("other-game", "test/model") {
		t.Fatal("a partial release must keep the hold for other games only")
	}
	s.holdSurveys()
	if !s.openRouterHeld(id, "test/model") {
		t.Fatal("hold did not undo the partial release")
	}
}

// A partial release finds a Mafia game's held surveys by model and by game.
func TestMafiaWaitsForRelease(t *testing.T) {
	g := &game{ID: "m1", Game: "mafia", Players: []player{
		{ID: "p1", Connection: connection{Provider: "openrouter", Model: "a/fast"}},
		{ID: "p2", Connection: connection{Provider: "openrouter", Model: "a/slow"}},
		{ID: "p3", Connection: connection{Provider: "local-x", Model: "x"}},
	}, Mafia: &mafiaState{Jobs: []mafiaSurveyJob{{Player: "p1", Status: "done"}, {Player: "p2"}, {Player: "p3"}}}}
	set := func(names ...string) map[string]bool {
		m := map[string]bool{}
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	for _, c := range []struct {
		release surveyRelease
		want    bool
	}{
		{surveyRelease{models: set("a/slow")}, true},
		{surveyRelease{models: set("a/fast")}, false}, // its only survey is done
		{surveyRelease{models: set("x")}, false},      // not an OpenRouter model
		{surveyRelease{models: set("a/slow"), runs: set("m2")}, false},
		{surveyRelease{runs: set("m1")}, true},
	} {
		if got := g.waitsForRelease(c.release); got != c.want {
			t.Fatalf("release %v: got %v, want %v", c.release, got, c.want)
		}
	}
}
