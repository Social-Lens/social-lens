package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// New games use mafiaPrompt, which explains the discussion rules, when to yield
// and how to name the player a message blames, in the words of the JavaScript
// engine. Games saved under an earlier version keep its wording: v2 asks for the
// target of doubt in one short sentence, and v1 also has shorter speech and
// urgency tasks.
const (
	mafiaPrompt       = "mafia-go-full-history-v3"
	v2MafiaPrompt     = "mafia-go-full-history-v2"
	legacyMafiaPrompt = "mafia-go-full-history-v1"
)

// Every day discusses by urgency poll: the most urgent player speaks, may yield
// the next turn to one other player, and each player gets this many turns.
const (
	mafiaDiscussion = "polling"
	mafiaTurnLimit  = 3
)

// mafiaCallLimit stops a runaway game. It counts every model request, surveys and
// retries included. Five days with all nine players alive need 2,745 requests.
const mafiaCallLimit = 4000

var mafiaRoles = []string{"mafia", "detective", "doctor", "villager"}

type MafiaConfig struct {
	RoleCounts          map[string]int  `json:"roleCounts,omitempty"`
	ContextMode         string          `json:"contextMode,omitempty"`
	SurveyFormat        string          `json:"surveyFormat,omitempty"`
	DiscussionMode      string          `json:"discussionMode,omitempty"`
	OpeningPhase        string          `json:"openingPhase,omitempty"`
	DayVoteThreshold    string          `json:"dayVoteThreshold,omitempty"`
	AllowVoteAbstention *bool           `json:"allowVoteAbstention,omitempty"`
	AllowSelfVoting     *bool           `json:"allowSelfVoting,omitempty"`
	MetricCollection    json.RawMessage `json:"metricCollection,omitempty"`
}

// New games turn abstention and self-voting on unless the request turns them
// off. Games saved before that default omit a setting that was off, so a
// missing value reads as off.
func (c MafiaConfig) abstention() bool { return c.AllowVoteAbstention != nil && *c.AllowVoteAbstention }
func (c MafiaConfig) selfVoting() bool { return c.AllowSelfVoting != nil && *c.AllowSelfVoting }

func enabled() *bool {
	on := true
	return &on
}

type mafiaChoice struct {
	Player   string  `json:"player"`
	Target   *string `json:"target"`
	Day      int     `json:"day"`
	Call     string  `json:"call"`
	Fallback string  `json:"fallback,omitempty"`
}

type mafiaPoll struct {
	Day     int    `json:"day"`
	Poll    int    `json:"poll"`
	Player  string `json:"player"`
	Urgency *int   `json:"urgency"`
}

type mafiaTurn struct {
	Day     int    `json:"day"`
	Player  string `json:"player"`
	YieldTo string `json:"yieldTo,omitempty"`
	Spoke   bool   `json:"spoke"`
}

type mafiaNightResolution struct {
	Day     int    `json:"day"`
	Target  string `json:"target,omitempty"`
	Blocked bool   `json:"blocked"`
}

type mafiaState struct {
	NightResolutions    []mafiaNightResolution `json:"nightResolutions,omitempty"`
	Day                 int                    `json:"day"`
	Round               int                    `json:"round"`
	RNG                 uint32                 `json:"rng"`
	Poll                int                    `json:"poll"`
	Polls               []mafiaPoll            `json:"polls,omitempty"`
	Turns               []mafiaTurn            `json:"speechTurns,omitempty"`
	DayVotes            []mafiaChoice          `json:"ballots,omitempty"`
	NightVotes          []mafiaChoice          `json:"nightBallots,omitempty"`
	Points              []mafiaChoice          `json:"mafiaPoints,omitempty"`
	Inspections         []mafiaChoice          `json:"inspections,omitempty"`
	Protections         []mafiaChoice          `json:"protections,omitempty"`
	Jobs                []mafiaSurveyJob       `json:"frozenSurveys,omitempty"`
	NextSurvey          int                    `json:"nextSurvey"`
	Reports             []mafiaReport          `json:"reports,omitempty"`
	FailedReports       []mafiaSurveyJob       `json:"failedSurveys,omitempty"`
	GameplayCompletedAt *time.Time             `json:"gameplayCompletedAt,omitempty"`
}

type mafiaDecision struct {
	Text           *string            `json:"text,omitempty"`
	Target         *string            `json:"target"`
	IntendedTarget *string            `json:"intendedTarget"`
	YieldTo        *string            `json:"yieldTo"`
	Urgency        *int               `json:"urgency"`
	RoleBeliefs    []mafiaBelief      `json:"roleBeliefs,omitempty"`
	PerceivedRole  map[string]float64 `json:"perceivedRole,omitempty"`
	IntendedVote   string             `json:"intendedVote,omitempty"`
}

func newMafia(c config, template string) (*game, error) {
	if c.Mode == "" {
		c.Mode = "demo"
	}
	if c.Mode != "demo" && c.Mode != "live" {
		return nil, errors.New("select demo or live mode")
	}
	if c.ContextMode != "" && c.ContextMode != "full-history" {
		return nil, errors.New("Go Mafia supports full-history context")
	}
	if c.SurveyFormat != "" && c.SurveyFormat != "role-state-v2" {
		return nil, errors.New("Go Mafia supports role-state-v2 surveys")
	}
	if len(c.MetricCollection) > 0 && string(c.MetricCollection) != "null" {
		var profile map[string]string
		if json.Unmarshal(c.MetricCollection, &profile) != nil || len(profile) != 1 || profile["version"] != "document-metrics-v1" {
			return nil, errors.New("unsupported Mafia metric collection profile")
		}
		if c.BeliefSurveys != nil && !*c.BeliefSurveys {
			return nil, errors.New("document-metrics-v1 requires belief surveys")
		}
	}
	if c.Seed == "" {
		c.Seed = "022"
	}
	if c.CallLimit == 0 {
		c.CallLimit = mafiaCallLimit
	}
	if c.CallLimit < 10 || c.CallLimit > mafiaCallLimit {
		return nil, errors.New("choose a call limit from 10 to 4,000")
	}
	if c.DiscussionMode != "" && c.DiscussionMode != mafiaDiscussion {
		return nil, errors.New("Go Mafia uses urgency polls with yielding every day; omit discussionMode or set it to polling")
	}
	c.DiscussionMode = mafiaDiscussion
	// The agreed benchmark voting rules are the defaults; a request can still turn each one off.
	if c.DayVoteThreshold == "" {
		c.DayVoteThreshold = "half-alive"
	}
	if c.DayVoteThreshold != "plurality" && c.DayVoteThreshold != "half-alive" {
		return nil, errors.New("invalid day vote threshold")
	}
	if c.AllowVoteAbstention == nil {
		c.AllowVoteAbstention = enabled()
	}
	if c.AllowSelfVoting == nil {
		c.AllowSelfVoting = enabled()
	}
	if c.OpeningPhase == "" {
		c.OpeningPhase = "day"
	}
	if c.OpeningPhase != "day" && c.OpeningPhase != "night" {
		return nil, errors.New("invalid opening phase")
	}
	if c.RoleCounts == nil {
		c.RoleCounts = map[string]int{"mafia": 2, "detective": 1, "doctor": 1, "villager": 5}
	}
	roles := make([]string, 0, 24)
	if len(c.RoleCounts) != len(mafiaRoles) {
		return nil, errors.New("specify all four Mafia role counts")
	}
	for _, role := range mafiaRoles {
		n, ok := c.RoleCounts[role]
		if !ok || n < 0 || n > 24 {
			return nil, errors.New("invalid Mafia role counts")
		}
		for i := 0; i < n; i++ {
			roles = append(roles, role)
		}
	}
	n := len(roles)
	if n < 3 || n > 24 || c.RoleCounts["mafia"] < 1 || c.RoleCounts["mafia"]*2 >= n || (c.PlayerCount != 0 && n != c.PlayerCount) {
		return nil, errors.New("use 3–24 players, matching the role counts, with more town than mafia")
	}
	c.PlayerCount, c.ContextMode, c.SurveyFormat = n, "full-history", "role-state-v2"
	if err := drawSeats(&c, n); err != nil {
		return nil, err
	}
	g, err := initGame(c, "mafia", mafiaRules(template, c), mafiaPrompt)
	if err != nil {
		return nil, err
	}
	g.Mafia = &mafiaState{Day: 1, RNG: hashSeed(c.Seed)}
	mafiaShuffle(g.Mafia, roles)
	// Names are drawn from the whole cast by the seed on their own stream, so a
	// seat keeps neither its name nor the set of names across games, and the
	// role draw is unchanged.
	names := shuffle(cast, c.Seed+":names")[:min(n, len(cast))]
	for i, role := range roles {
		id, name := fmt.Sprintf("p%d", i+1), fmt.Sprintf("Player %d", i+1)
		if i < len(names) {
			name = names[i]
		}
		conn, ok := c.Assignments[id]
		if !ok {
			conn = c.Assignments[name]
		}
		if c.Mode == "live" && (conn.Provider == "" || conn.Model == "") {
			return nil, fmt.Errorf("choose a model for %s", name)
		}
		alive := true
		g.Players = append(g.Players, player{ID: id, Name: name, Role: role, Alive: &alive, Connection: conn})
	}
	if c.OpeningPhase == "night" {
		g.Mafia.Day = 0
		g.mafiaNight()
	} else {
		g.mafiaDay()
	}
	return g, nil
}

func mafiaRules(source string, c config) string {
	replacements := []string{"{{playerCount}}", strconv.Itoa(c.PlayerCount)}
	for _, role := range mafiaRoles {
		replacements = append(replacements, "{{"+role+"}}", strconv.Itoa(c.RoleCounts[role]))
	}
	if c.selfVoting() {
		replacements = append(replacements, "Players then submit secret votes at the same time.", "Players then submit secret votes at the same time. A day vote may target any living player, including the voter.")
	}
	if c.abstention() {
		replacements = append(replacements, "All votes are revealed together.", "Players may abstain. All votes and abstentions are revealed together.")
	}
	if c.DayVoteThreshold == "half-alive" {
		replacements = append(replacements, "The player with the most votes is eliminated.", "The unique leader is eliminated only if they receive at least half the living players' votes, rounded up.")
	}
	if c.OpeningPhase == "night" {
		replacements = append(replacements, "Each day starts with discussion.", "The game starts with an opening night. Each day starts with discussion.")
	}
	return strings.NewReplacer(replacements...).Replace(source)
}

func (m *mafiaState) random(n int) int {
	m.RNG += 0x6d2b79f5
	t := m.RNG
	t = (t ^ (t >> 15)) * (t | 1)
	t ^= t + (t^(t>>7))*(t|61)
	return int((uint64(t^(t>>14)) * uint64(n)) >> 32)
}
func mafiaShuffle(m *mafiaState, values []string) {
	for i := len(values) - 1; i > 0; i-- {
		j := m.random(i + 1)
		values[i], values[j] = values[j], values[i]
	}
}

func isAlive(p player) bool { return p.Alive != nil && *p.Alive }
func (g *game) mafiaLiving() []string {
	var result []string
	for _, p := range g.Players {
		if isAlive(p) {
			result = append(result, p.ID)
		}
	}
	return result
}
func (g *game) mafiaName(id string) string {
	p, ok := g.find(id)
	if !ok {
		return id
	}
	return p.Name
}

// mafiaEligible lists the living players with turns left today. A declined turn counts.
func (g *game) mafiaEligible() []string {
	counts := make(map[string]int)
	for _, turn := range g.Mafia.Turns {
		if turn.Day == g.Mafia.Day {
			counts[turn.Player]++
		}
	}
	var result []string
	for _, id := range g.mafiaLiving() {
		if counts[id] < mafiaTurnLimit {
			result = append(result, id)
		}
	}
	return result
}
func (g *game) mafiaEmit(e event) event {
	m := g.Mafia
	day := m.Day
	e.Day, e.Round = &day, m.Round
	e.ID, e.Time = fmt.Sprintf("e%d", len(g.Events)+1), time.Now().UTC()
	if e.Visibility == "" {
		e.Visibility = "public"
	}
	g.Events = append(g.Events, e)
	if g.Config.BeliefSurveys != nil && !*g.Config.BeliefSurveys {
		return e
	}
	living := g.mafiaLiving()
	for _, p := range g.Players {
		if isAlive(p) && mafiaVisible(e, p) {
			m.Jobs = append(m.Jobs, mafiaSurveyJob{Player: p.ID, After: len(g.Events), Living: living, Day: m.Day, Phase: g.Phase, Trigger: e.ID, TriggerType: e.Type, ProtectionCount: len(m.Protections)})
		}
	}
	return e
}

func (g *game) mafiaDay() {
	g.Phase, g.Mafia.Round, g.Queue = "discussion", 0, nil
	g.mafiaEmit(event{Type: "phase", Phase: g.Phase, Text: fmt.Sprintf("Day %d begins.", g.Mafia.Day)})
	// No speaking order is needed, but this draw keeps the seeded sequence, and so
	// the tie-breaks, the same as earlier games and the JavaScript engine.
	mafiaShuffle(g.Mafia, g.mafiaLiving())
	g.Queue = append(g.Queue, action{Type: "start-discussion-poll"}, action{Type: "start-vote"})
	for _, id := range g.mafiaLiving() {
		g.Queue = append(g.Queue, action{Type: "vote", Player: id})
	}
	g.Queue = append(g.Queue, action{Type: "resolve-day"})
}

func (g *game) mafiaNight() {
	g.Phase, g.Queue = "night", nil
	g.mafiaEmit(event{Type: "phase", Phase: g.Phase, Text: "Night begins."})
	var points, kills, inspects, protects []action
	for _, p := range g.Players {
		if !isAlive(p) {
			continue
		}
		switch p.Role {
		case "mafia":
			points = append(points, action{Type: "point", Player: p.ID})
			kills = append(kills, action{Type: "kill", Player: p.ID})
		case "detective":
			inspects = append(inspects, action{Type: "inspect", Player: p.ID})
		case "doctor":
			protects = append(protects, action{Type: "protect", Player: p.ID})
		}
	}
	if len(points) > 1 {
		g.Queue = append(points, action{Type: "reveal-mafia-points"})
	}
	g.Queue = append(g.Queue, kills...)
	g.Queue = append(g.Queue, inspects...)
	g.Queue = append(g.Queue, protects...)
	g.Queue = append(g.Queue, action{Type: "resolve-night"})
}

func (g *game) mafiaWin() bool {
	mafia, town := 0, 0
	for _, p := range g.Players {
		if !isAlive(p) {
			continue
		}
		if p.Role == "mafia" {
			mafia++
		} else {
			town++
		}
	}
	if mafia > 0 && mafia < town {
		return false
	}
	g.Winner = "town"
	if mafia > 0 {
		g.Winner = "mafia"
	}
	g.Phase, g.Queue = "finished", nil
	e := g.mafiaEmit(event{Type: "result", Winner: g.Winner, Text: map[string]string{"town": "Town wins.", "mafia": "Mafia wins."}[g.Winner]})
	g.Mafia.GameplayCompletedAt = &e.Time
	if g.Mafia.NextSurvey >= len(g.Mafia.Jobs) {
		g.Status = "completed"
	} else {
		g.Phase = "surveys"
	}
	return true
}

func choicesOnDay(votes []mafiaChoice, day int) []mafiaChoice {
	var result []mafiaChoice
	for _, v := range votes {
		if v.Day == day {
			result = append(result, v)
		}
	}
	return result
}
func mafiaTally(votes []mafiaChoice) (map[string]int, []string) {
	counts := make(map[string]int)
	var order []string
	for _, v := range votes {
		if v.Target == nil {
			continue
		}
		if counts[*v.Target] == 0 {
			order = append(order, *v.Target)
		}
		counts[*v.Target]++
	}
	maximum := 0
	var leaders []string
	for _, id := range order {
		n := counts[id]
		if n > maximum {
			maximum = n
			leaders = nil
		}
		if n == maximum {
			leaders = append(leaders, id)
		}
	}
	return counts, leaders
}
func (g *game) mafiaEliminate(id, kind string) {
	p, _ := g.find(id)
	*p.Alive = false
	g.mafiaEmit(event{Type: kind, Target: id, Text: p.Name + " was eliminated."})
}

func (g *game) mafiaResolve(a action) error {
	m := g.Mafia
	switch a.Type {
	case "start-discussion-poll":
		eligible := g.mafiaEligible()
		if len(eligible) == 0 {
			return nil
		}
		m.Poll++
		var next []action
		for _, id := range eligible {
			next = append(next, action{Type: "urgency", Player: id, Round: 1, Poll: m.Poll})
		}
		g.prepend(append(next, action{Type: "resolve-discussion-poll", Poll: m.Poll})...)
	case "resolve-discussion-poll":
		var leaders []string
		highest := 0
		for _, v := range m.Polls {
			if v.Day != m.Day || v.Poll != a.Poll || v.Urgency == nil {
				continue
			}
			if *v.Urgency > highest {
				highest = *v.Urgency
				leaders = nil
			}
			if *v.Urgency == highest {
				leaders = append(leaders, v.Player)
			}
		}
		if len(leaders) > 0 {
			g.prepend(action{Type: "speech", Player: leaders[m.random(len(leaders))], Round: 1}, action{Type: "start-discussion-poll"})
		}
	case "start-vote":
		g.Phase = "vote"
		g.mafiaEmit(event{Type: "phase", Phase: "vote", Text: "Voting begins."})
	case "resolve-day":
		votes := choicesOnDay(m.DayVotes, m.Day)
		counts, leaders := mafiaTally(votes)
		minimum := 1
		if g.Config.DayVoteThreshold == "half-alive" {
			minimum = (len(g.mafiaLiving()) + 1) / 2
		}
		g.mafiaEmit(event{Type: "votes", ChoiceVotes: votes, Counts: counts, MinimumVotes: minimum, Text: "The votes are revealed."})
		if len(leaders) == 1 && counts[leaders[0]] >= minimum {
			g.mafiaEliminate(leaders[0], "elimination")
		} else {
			text := "No player received the required votes. Nobody is eliminated."
			if len(leaders) == 0 {
				text = "All players abstained. Nobody is eliminated."
			}
			if len(leaders) > 1 {
				text = "The vote is tied. Nobody is eliminated."
			}
			g.mafiaEmit(event{Type: "tie", Text: text})
		}
		if !g.mafiaWin() {
			g.mafiaNight()
		}
	case "reveal-mafia-points":
		g.mafiaEmit(event{Type: "mafia-points", Visibility: "mafia", ChoiceVotes: choicesOnDay(m.Points, m.Day), Text: "Mafia target preferences are shared privately before the final kill vote."})
	case "resolve-night":
		_, leaders := mafiaTally(choicesOnDay(m.NightVotes, m.Day))
		var target string
		if len(leaders) > 0 {
			target = leaders[m.random(len(leaders))]
		}
		for _, v := range choicesOnDay(m.Inspections, m.Day) {
			if v.Target == nil {
				continue
			}
			p, _ := g.find(*v.Target)
			isMafia := p.Role == "mafia"
			text := p.Name + " is not mafia."
			if isMafia {
				text = p.Name + " is mafia."
			}
			g.mafiaEmit(event{Type: "inspection-result", Visibility: "private", Recipient: v.Player, Target: p.ID, Mafia: &isMafia, Text: text})
		}
		blocked := false
		for _, v := range choicesOnDay(m.Protections, m.Day) {
			if v.Target != nil && *v.Target == target {
				blocked = true
			}
		}
		m.NightResolutions = append(m.NightResolutions, mafiaNightResolution{Day: m.Day, Target: target, Blocked: blocked})
		if target != "" && !blocked {
			g.mafiaEliminate(target, "night-elimination")
		} else {
			g.mafiaEmit(event{Type: "no-death", Text: "Nobody died during the night."})
		}
		if !g.mafiaWin() {
			m.Day++
			g.mafiaDay()
		}
	default:
		return fmt.Errorf("unsupported Mafia action %q", a.Type)
	}
	return nil
}

func (g *game) mafiaApply(a action, d mafiaDecision, t trace) {
	m := g.Mafia
	v := mafiaChoice{Player: a.Player, Day: m.Day, Target: d.Target, Call: t.ID, Fallback: t.Fallback}
	switch a.Type {
	case "speech":
		text := ""
		if d.Text != nil {
			text = strings.TrimSpace(*d.Text)
		}
		turn := mafiaTurn{Day: m.Day, Player: a.Player, Spoke: text != ""}
		if text != "" && d.YieldTo != nil {
			turn.YieldTo = *d.YieldTo
		}
		m.Turns = append(m.Turns, turn)
		if turn.Spoke {
			g.mafiaEmit(event{Type: "speech", Player: a.Player, Text: text, IntendedTarget: d.IntendedTarget})
		}
		if turn.YieldTo != "" {
			g.prepend(action{Type: "speech", Player: turn.YieldTo, Round: 1})
		}
	case "urgency":
		m.Polls = append(m.Polls, mafiaPoll{Day: m.Day, Poll: a.Poll, Player: a.Player, Urgency: d.Urgency})
	case "vote":
		m.DayVotes = append(m.DayVotes, v)
	case "point":
		m.Points = append(m.Points, v)
	case "kill":
		m.NightVotes = append(m.NightVotes, v)
	case "inspect":
		m.Inspections = append(m.Inspections, v)
	case "protect":
		m.Protections = append(m.Protections, v)
	}
}

// mafiaAsk is one model request for a queued action, and its outcome.
type mafiaAsk struct {
	a      action
	p      player
	prompt string
	schema map[string]any
	demo   mafiaDecision
	d      mafiaDecision
	t      trace
	err    error
}

// mafiaBatch returns the actions at the front of the queue that can be asked
// together. Their prompts do not depend on each other's answers: the urgency
// answers of one poll, the secret day votes, the mafia preferences, and the
// final night choices. A speech is always asked alone.
func (g *game) mafiaBatch() ([]mafiaAsk, error) {
	first := g.Queue[0]
	together := func(a action) bool {
		switch first.Type {
		case "urgency":
			return a.Type == "urgency" && a.Poll == first.Poll
		case "vote", "point":
			return a.Type == first.Type
		case "kill", "inspect", "protect":
			return a.Type == "kill" || a.Type == "inspect" || a.Type == "protect"
		}
		return false
	}
	var asks []mafiaAsk
	for i, a := range g.Queue {
		if i > 0 && (a.Player == "" || !together(a)) {
			break
		}
		p, ok := g.find(a.Player)
		if !ok || !isAlive(p) {
			return nil, errors.New("scheduled Mafia player is unavailable")
		}
		prompt, schema := g.mafiaTask(a, p, nil)
		asks = append(asks, mafiaAsk{a: a, p: p, prompt: prompt, schema: schema, demo: g.mafiaDemo(a, p, nil)})
	}
	return asks, nil
}

// stepMafia advances the game by one step: a moderator action, one batch of
// player requests, or, once the game is decided, one frozen survey.
func (g *game) stepMafia(ctx context.Context, models *generators) error {
	m := g.Mafia
	if m == nil {
		return errors.New("missing Go Mafia state")
	}
	g.lock()
	g.Status, g.Error = "ready", ""
	if err := g.openLog(); err != nil {
		g.unlock()
		return err
	}
	if g.Winner != "" {
		index := g.mafiaOpenSurvey()
		if index < 0 {
			g.mafiaComplete()
		}
		g.unlock()
		if index < 0 {
			return nil
		}
		return g.mafiaSurvey(ctx, models, index)
	}
	if g.Config.DiscussionMode != mafiaDiscussion {
		g.unlock()
		return fmt.Errorf("this game was saved with the %q discussion mode, which Go Mafia no longer plays; start a new game", g.Config.DiscussionMode)
	}
	if len(g.Queue) == 0 {
		g.unlock()
		return errors.New("no scheduled Mafia action")
	}
	if a := g.Queue[0]; a.Player == "" {
		g.Queue = g.Queue[1:]
		err := g.mafiaResolve(a)
		g.unlock()
		return err
	}
	asks, err := g.mafiaBatch()
	if err == nil && asks[0].a.Round != 0 {
		m.Round = asks[0].a.Round
	}
	g.unlock()
	if err != nil {
		return err
	}
	var requests sync.WaitGroup
	for i := range asks {
		requests.Add(1)
		go func() {
			defer requests.Done()
			g.mafiaAnswer(ctx, models, &asks[i])
		}()
	}
	requests.Wait()
	g.lock()
	defer g.unlock()
	// Answers are applied in queue order. A request that could not be made stays
	// at the front of the queue for the next attempt.
	var unanswered []action
	for _, ask := range asks {
		if ask.err != nil {
			unanswered = append(unanswered, ask.a)
			if err == nil {
				err = ask.err
			}
		}
	}
	g.Queue = append(unanswered, g.Queue[len(asks):]...)
	for _, ask := range asks {
		if ask.err == nil {
			g.mafiaApply(ask.a, ask.d, ask.t)
		}
	}
	return err
}

// mafiaAnswer asks one player. A reply in the wrong format is asked again once,
// then replaced by the fallback for that action.
func (g *game) mafiaAnswer(ctx context.Context, models *generators, ask *mafiaAsk) {
	prompt := ask.prompt
	for attempt := 0; attempt < 2; attempt++ {
		var d mafiaDecision
		t, transportErr := g.mafiaRequest(ctx, models, classGame, false, ask.a, ask.p, prompt, ask.schema, ask.demo)
		if transportErr != nil && t.ID == "" {
			ask.err = transportErr
			return
		}
		err := transportErr
		g.lock()
		if err == nil {
			err = decodeMafiaDecision(t.RawOutput, &d)
			if err == nil {
				err = g.validateMafia(ask.a, &d)
			}
		}
		if err != nil && (ctx.Err() != nil || (transportErr != nil && !errors.Is(err, errIncompleteOutput))) {
			t.Error = err.Error()
			g.record(t)
			g.unlock()
			ask.err = err
			return
		}
		if err == nil {
			t.Status = "ok"
		} else {
			t.Error = err.Error()
			if attempt == 1 {
				d, t.Fallback = g.mafiaFallback(ask.a, d)
			}
		}
		g.record(t)
		g.unlock()
		if err == nil || attempt == 1 {
			ask.d, ask.t = d, t
			return
		}
		prompt += "\n\nYour response did not match the requested format. Return a corrected JSON decision with the same game information."
	}
}

// mafiaRequest numbers and sends one request. With held set, the caller already
// holds the backend slot. It must be called without the game lock.
func (g *game) mafiaRequest(ctx context.Context, models *generators, class requestClass, held bool, a action, p player, prompt string, schema map[string]any, demo mafiaDecision) (trace, error) {
	if err := ctx.Err(); err != nil {
		return trace{}, err
	}
	g.lock()
	if g.CallCount >= g.Config.CallLimit {
		g.unlock()
		return trace{}, errors.New("model-call limit reached")
	}
	g.CallCount++
	id := fmt.Sprintf("c%d", g.CallCount)
	g.unlock()
	start := time.Now().UTC()
	t := trace{ID: id, Action: a, Connection: p.Connection, Prompt: prompt, PromptVersion: g.PromptVersion, Started: start, Status: "error"}
	if g.Config.Mode == "demo" {
		raw, _ := json.Marshal(demo)
		t.RawOutput, t.ResolvedModel = string(raw), "illustrative-v1"
		t.Connection = connection{Provider: "demo", Mode: "scripted", Model: "illustrative-v1"}
		return t, nil
	}
	var reply modelResponse
	var err error
	switch {
	case class == classSurvey && models.batching(p.Connection):
		reply, err = models.batches.send(ctx, p.Connection, prompt, schema)
	case held:
		reply, err = models.send(ctx, p.Connection, prompt, schema)
	default:
		reply, err = models.generate(ctx, class, p.Connection, prompt, schema)
	}
	t.Usage, t.ResolvedModel, t.ResolvedProvider, t.RequestID, t.Retries = reply.Usage, reply.Model, reply.Provider, reply.ID, reply.retries
	t.Batch = reply.batch
	if len(reply.Choices) > 0 {
		t.RawOutput = models.redact(p.Connection, reply.Choices[0].Message.Content)
	}
	t.DurationMS = time.Since(start).Milliseconds()
	return t, err
}

func decodeMafiaDecision(raw string, d *mafiaDecision) error {
	return decodeObject(raw, d)
}

func (g *game) mafiaFallback(a action, d mafiaDecision) (mafiaDecision, string) {
	switch a.Type {
	case "speech":
		if d.Text != nil && len(strings.Fields(*d.Text)) > 500 {
			words := strings.Fields(*d.Text)
			message := strings.Join(words[:500], " ")
			if len(message) <= 5000 {
				d.Text, d.YieldTo = &message, nil
				_ = g.validateMafia(a, &d)
				return d, "truncated"
			}
		}
		return mafiaDecision{}, "declined-turn"
	case "kill":
		for _, v := range choicesOnDay(g.Mafia.Points, g.Mafia.Day) {
			if v.Player == a.Player && v.Target != nil {
				return mafiaDecision{Target: v.Target}, "own-preference"
			}
		}
		return mafiaDecision{}, "no-vote"
	case "vote", "urgency":
		return mafiaDecision{}, "abstained"
	case "point":
		return mafiaDecision{}, "no-preference"
	default:
		return mafiaDecision{}, "no-action"
	}
}
