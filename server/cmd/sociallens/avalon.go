package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

type config struct {
	parallelAvalon bool
	MafiaConfig
	Mode             string                `json:"mode"`
	Label            string                `json:"label"`
	Seed             string                `json:"seed"`
	PlayerCount      int                   `json:"playerCount"`
	Roles            []string              `json:"roles"`
	Assignments      map[string]connection `json:"assignments"`
	SeatPool         *seatPool             `json:"seatPool,omitempty"`
	BeliefSurveys    *bool                 `json:"beliefSurveys"`
	DetailedAnalysis bool                  `json:"detailedAnalysis"`
	CallLimit        int                   `json:"callLimit"`
}

type player struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	Connection connection `json:"connection"`
	Alive      *bool      `json:"alive,omitempty"`
}

type action struct {
	Discussion     string `json:"discussion,omitempty"`
	Type           string `json:"type"`
	Player         string `json:"player,omitempty"`
	Checkpoint     string `json:"checkpoint,omitempty"`
	CheckpointType string `json:"checkpointType,omitempty"`
	SurveyMission  int    `json:"surveyMission,omitempty"`
	Mission        int    `json:"mission,omitempty"`
	Round          int    `json:"round,omitempty"`
	Poll           int    `json:"poll,omitempty"`
	Target         string `json:"target,omitempty"`
	Recipient      string `json:"recipient,omitempty"`
}

type ballot struct {
	Player  string `json:"player"`
	Approve bool   `json:"approve"`
}

type missionCard struct {
	Player  string `json:"player"`
	Mission int    `json:"mission"`
	Succeed bool   `json:"succeed"`
}

type belief struct {
	LegacyEvil    *float64           `json:"evilProbability,omitempty"`
	Player        string             `json:"player"`
	Probabilities map[string]float64 `json:"roleProbabilities"`
}

type survey struct {
	Player         string             `json:"player"`
	Checkpoint     string             `json:"checkpoint"`
	CheckpointType string             `json:"checkpointType"`
	Mission        int                `json:"mission"`
	Beliefs        []belief           `json:"beliefs"`
	Perceived      map[string]float64 `json:"perceivedRoleProbabilities,omitempty"`
	IntendedVote   string             `json:"intendedVote,omitempty"`
	Time           time.Time          `json:"time"`
}

type event struct {
	ID             string         `json:"id"`
	Time           time.Time      `json:"time"`
	Type           string         `json:"type"`
	Visibility     string         `json:"visibility"`
	Mission        int            `json:"mission"`
	Player         string         `json:"player,omitempty"`
	Target         string         `json:"target,omitempty"`
	Text           string         `json:"text"`
	Team           []string       `json:"team,omitempty"`
	Votes          []ballot       `json:"votes,omitempty"`
	Approved       *bool          `json:"approved,omitempty"`
	Automatic      bool           `json:"automatic,omitempty"`
	Outcome        string         `json:"outcome,omitempty"`
	Fails          *int           `json:"fails,omitempty"`
	Winner         string         `json:"winner,omitempty"`
	IntendedTarget *string        `json:"intendedTarget,omitempty"`
	Day            *int           `json:"day,omitempty"`
	Round          int            `json:"round,omitempty"`
	Phase          string         `json:"phase,omitempty"`
	Recipient      string         `json:"recipient,omitempty"`
	Mafia          *bool          `json:"mafia,omitempty"`
	ChoiceVotes    []mafiaChoice  `json:"ballots,omitempty"`
	Counts         map[string]int `json:"counts,omitempty"`
	MinimumVotes   int            `json:"minimumVotes,omitempty"`
}

type trace struct {
	Action           action         `json:"action"`
	ID               string         `json:"id"`
	Prompt           string         `json:"prompt"`
	PromptVersion    string         `json:"promptVersion"`
	Connection       connection     `json:"connection"`
	Started          time.Time      `json:"started"`
	DurationMS       int64          `json:"durationMs"`
	RawOutput        string         `json:"rawOutput,omitempty"`
	Usage            map[string]any `json:"usage,omitempty"`
	ResolvedModel    string         `json:"resolvedModel,omitempty"`
	ResolvedProvider string         `json:"resolvedProvider,omitempty"`
	RequestID        string         `json:"providerRequestId,omitempty"`
	Batch            string         `json:"batch,omitempty"` // the OpenRouter batch that answered it
	Status           string         `json:"status"`
	Error            string         `json:"error,omitempty"`
	Fallback         string         `json:"fallback,omitempty"`
	Retries          int            `json:"retries,omitempty"`
}

// New games use avalonPrompt, which discusses every team proposal the way Go
// Mafia discusses a day: an urgency poll before every turn, yielding, three
// turns per player, 500-word speeches, and a frozen survey after every event.
// Games saved under an earlier version keep its schedule, prompts and limits.
const (
	legacyAvalonPrompt = "avalon-go-names-v1"
	v2AvalonPrompt     = "avalon-go-urgency-v2"
	avalonPrompt       = "avalon-go-polling-v3"
)

// avalonCallLimit is the default and maximum for new games, as in Mafia. Games
// saved under v2 keep 1,600 and 2,000.
const avalonCallLimit = 4000

type avalonPoll struct {
	Discussion int    `json:"discussion"`
	Poll       int    `json:"poll"`
	Player     string `json:"player"`
	Urgency    *int   `json:"urgency"`
}

type avalonTurn struct {
	Discussion int    `json:"discussion"`
	Player     string `json:"player"`
	YieldTo    string `json:"yieldTo,omitempty"`
	Spoke      bool   `json:"spoke"`
}

type game struct {
	AvalonAsync bool              `json:"parallelAvalon,omitempty"`
	AvalonJobs  []avalonSurveyJob `json:"frozenAvalonSurveys,omitempty"`
	// The v3 discussion: the number of the current discussion, the polls and the
	// speaking turns, declined turns included.
	AvalonDiscussion int          `json:"avalonDiscussion,omitempty"`
	AvalonPoll       int          `json:"avalonPoll,omitempty"`
	AvalonPolls      []avalonPoll `json:"avalonPolls,omitempty"`
	AvalonTurns      []avalonTurn `json:"avalonTurns,omitempty"`

	Mafia             *mafiaState    `json:"mafiaState,omitempty"`
	ID                string         `json:"id"`
	Game              string         `json:"game"`
	Status            string         `json:"status"`
	Phase             string         `json:"phase"`
	Created           time.Time      `json:"created"`
	Config            config         `json:"config"`
	Rules             string         `json:"rules"`
	PromptVersion     string         `json:"participantPromptVersion"`
	Players           []player       `json:"players"`
	Queue             []action       `json:"queue"`
	Events            []event        `json:"events"`
	Surveys           []survey       `json:"surveys"`
	Votes             []ballot       `json:"votes"`
	Missions          []missionCard  `json:"missions"`
	Traces            []trace        `json:"traces"`
	SkippedSurveys    []action       `json:"skippedSurveys,omitempty"`
	Proposals         []event        `json:"proposals"`
	DiscussionUrgency map[string]int `json:"discussionUrgency,omitempty"`
	PendingTeam       []string       `json:"pendingTeam,omitempty"`
	Mission           int            `json:"mission"`
	Leader            int            `json:"leader"`
	RejectedTeams     int            `json:"rejectedTeams"`
	Successes         int            `json:"successes"`
	Failures          int            `json:"failures"`
	CallCount         int            `json:"callCount"`
	Winner            string         `json:"winner"`
	AssassinTarget    string         `json:"assassinTarget,omitempty"`
	Error             string         `json:"error,omitempty"`
	FormatVersion     int            `json:"formatVersion,omitempty"`
	Calls             []callSummary  `json:"calls,omitempty"`

	mu  *sync.Mutex // guards the game while its requests run side by side
	log *callLog    // Mafia call log; nil keeps calls inline in Traces
}

// New Mafia and Avalon games draw their players from these fifteen names by the
// seed. Saved games keep the names they were created with.
var cast = []string{"Maya", "Arjun", "Elena", "Noah", "Zara", "Leo", "Isha", "Sam", "Priya", "Theo", "Omar", "Lucia", "Kenji", "Amara", "Felix"}
var missionSizes = map[int][5]int{
	5: {2, 3, 2, 3, 3}, 6: {2, 3, 4, 3, 4}, 7: {2, 3, 3, 4, 4}, 8: {3, 4, 4, 5, 5}, 9: {3, 4, 4, 5, 5}, 10: {3, 4, 4, 5, 5},
}
var evilCounts = map[int]int{5: 2, 6: 2, 7: 3, 8: 3, 9: 3, 10: 4}

func evil(role string) bool {
	return slices.Contains([]string{"Assassin", "Morgana", "Mordred", "Oberon", "Minion"}, role)
}

func defaultRoles(count int) []string {
	if count == 5 {
		return []string{"Merlin", "Loyal Servant", "Loyal Servant", "Assassin", "Minion"}
	}
	roles := []string{"Merlin", "Percival"}
	for len(roles) < count-evilCounts[count] {
		roles = append(roles, "Loyal Servant")
	}
	roles = append(roles, "Assassin", "Morgana")
	switch count {
	case 7, 8:
		roles = append(roles, "Minion")
	case 9:
		roles = append(roles, "Mordred")
	case 10:
		roles = append(roles, "Mordred", "Oberon")
	}
	return roles
}

func hashSeed(seed string) uint32 {
	hash := uint32(2166136261)
	for _, ch := range seed {
		first := utf16.Encode([]rune{ch})[0]
		hash = (hash ^ uint32(first)) * 16777619
	}
	return hash
}

func shuffle(values []string, seed string) []string {
	out := slices.Clone(values)
	state := hashSeed(seed)
	for i := len(out) - 1; i > 0; i-- {
		state = state*1664525 + 1013904223
		j := int(state % uint32(i+1))
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func newGame(c config, rules string) (*game, error) {
	return newAvalon(c, rules, avalonPrompt)
}

// newAvalon creates a game under the given prompt version. Only tests create
// games under an earlier version.
func newAvalon(c config, rules, version string) (*game, error) {
	if c.PlayerCount == 0 {
		c.PlayerCount = 5
	}
	n := c.PlayerCount
	if _, ok := missionSizes[n]; !ok {
		return nil, errors.New("Avalon supports 5–10 players")
	}
	if c.Roles == nil {
		c.Roles = defaultRoles(n)
	}
	if len(c.Roles) != n {
		return nil, errors.New("choose one role for each player")
	}
	bad, merlin, assassin := 0, 0, 0
	for _, role := range c.Roles {
		switch role {
		case "Merlin":
			merlin++
		case "Percival", "Loyal Servant":
		default:
			if !evil(role) {
				return nil, fmt.Errorf("unknown Avalon role %q", role)
			}
			bad++
			if role == "Assassin" {
				assassin++
			}
		}
	}
	if merlin != 1 || assassin != 1 || bad != evilCounts[n] {
		return nil, errors.New("use the standard good and evil balance with one Merlin and one Assassin")
	}
	if c.Mode == "" {
		c.Mode = "demo"
	}
	if c.Mode != "demo" && c.Mode != "live" {
		return nil, errors.New("select demo or live mode")
	}
	if c.Seed == "" {
		c.Seed = "avalon-001"
	}
	limit, maximum := 1600, 2000
	if version == avalonPrompt {
		limit, maximum = avalonCallLimit, avalonCallLimit
		// Every v3 game surveys every event, so it always has the detailed analysis.
		c.DetailedAnalysis = true
	}
	if c.CallLimit == 0 {
		c.CallLimit = limit
	}
	if c.CallLimit < 10 || c.CallLimit > maximum {
		return nil, fmt.Errorf("choose a call limit from 10 to %d,%03d", maximum/1000, maximum%1000)
	}
	if err := drawSeats(&c, n); err != nil {
		return nil, err
	}
	g, err := initGame(c, "avalon", rules, version)
	if err != nil {
		return nil, err
	}
	// v3 surveys are always frozen snapshots collected beside the game.
	g.AvalonAsync = c.parallelAvalon || version == avalonPrompt
	g.Mission = 1
	g.Phase = "opening-discussion"
	if version == avalonPrompt {
		g.Phase = "proposal"
	}
	// Like Mafia, a game draws its players from the whole cast by the seed.
	names, roles := shuffle(cast, c.Seed+":names")[:n], shuffle(c.Roles, c.Seed+":roles")
	for i, name := range names {
		conn, ok := c.Assignments[name]
		if !ok {
			conn = c.Assignments[fmt.Sprintf("p%d", i+1)]
		}
		if c.Mode == "live" && (conn.Provider == "" || conn.Model == "") {
			return nil, fmt.Errorf("choose a model for %s", name)
		}
		g.Players = append(g.Players, player{ID: name, Name: name, Role: roles[i], Connection: conn})
	}
	g.Leader = int(hashSeed(c.Seed+":first-leader") % uint32(n))
	opening := g.emit(event{Type: "phase", Phase: g.Phase, Text: "The council gathers. Mission 1 begins."})
	if version == avalonPrompt {
		g.scheduleProposal()
		return g, nil
	}
	g.discussion()
	g.prepend(g.checkpoints(opening, "baseline")...)
	return g, nil
}

func initGame(c config, kind, rules, version string) (*game, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	uuid := hex.EncodeToString(id)
	return &game{ID: uuid[:8] + "-" + uuid[8:12] + "-" + uuid[12:16] + "-" + uuid[16:20] + "-" + uuid[20:], Game: kind, Status: "ready", Created: time.Now().UTC(), Config: c, Rules: rules, PromptVersion: version}, nil
}

func (g *game) find(id string) (player, bool) {
	for _, p := range g.Players {
		if p.ID == id {
			return p, true
		}
	}
	return player{}, false
}

func (g *game) emit(e event) event {
	e.Time, e.ID, e.Visibility, e.Mission = time.Now().UTC(), fmt.Sprintf("e%d", len(g.Events)+1), "public", g.Mission
	g.Events = append(g.Events, e)
	if g.PromptVersion == avalonPrompt {
		g.freezeSurveys(e)
	}
	return e
}

// freezeSurveys queues a v3 survey for every player after every information
// event, as Mafia does: the opening, each proposal, speech and revision, each
// vote result, each mission result and the assassination. The result adds no
// information, so it has none.
func (g *game) freezeSurveys(e event) {
	if (g.Config.BeliefSurveys != nil && !*g.Config.BeliefSurveys) || e.Type == "result" {
		return
	}
	kind := map[string]string{"phase": "baseline", "mission-result": "mission"}[e.Type]
	if kind == "" {
		kind = e.Type
	}
	// A team is pending from its proposal until its votes are revealed.
	var team []string
	if e.Type == "draft-proposal" || e.Type == "speech" || e.Type == "proposal" {
		team = slices.Clone(g.PendingTeam)
	}
	for _, p := range g.Players {
		a := action{Type: "survey", Player: p.ID, Checkpoint: e.ID, CheckpointType: kind, SurveyMission: e.Mission}
		g.AvalonJobs = append(g.AvalonJobs, avalonSurveyJob{Action: a, Events: len(g.Events), Cards: len(g.Missions), Leader: g.Leader, Team: team})
	}
}

func (g *game) prepend(actions ...action) { g.Queue = append(actions, g.Queue...) }

func (g *game) scheduleProposal() {
	g.Phase = "proposal"
	g.PendingTeam = nil
	g.Queue = []action{{Type: "propose", Player: g.Players[g.Leader].ID}}
}

func (g *game) discussion() {
	if g.PromptVersion == v2AvalonPrompt {
		g.PendingTeam = nil
		g.scheduleUrgency("opening")
		return
	}
	g.Phase, g.Queue = "discussion", nil
	for _, p := range g.Players {
		g.Queue = append(g.Queue, action{Type: "speech", Player: p.ID})
	}
	g.Queue = append(g.Queue, action{Type: "propose", Player: g.Players[g.Leader].ID})
}

// Polls are private and all players see the same public state before anyone speaks.
func (g *game) scheduleUrgency(discussion string) {
	g.Phase = discussion + "-discussion"
	g.DiscussionUrgency = make(map[string]int, len(g.Players))
	g.Queue = nil
	for _, p := range g.Players {
		g.Queue = append(g.Queue, action{Type: "urgency", Player: p.ID, Discussion: discussion})
	}
	g.Queue = append(g.Queue, action{Type: "resolve-discussion", Discussion: discussion})
}

func (g *game) orderDiscussion(discussion string) {
	names := make([]string, 0, len(g.Players))
	for _, p := range g.Players {
		names = append(names, p.ID)
	}
	seed := fmt.Sprintf("%s:discussion:%d:%d:%s", g.Config.Seed, g.Mission, g.RejectedTeams, discussion)
	order := shuffle(names, seed)
	sort.SliceStable(order, func(i, j int) bool { return g.DiscussionUrgency[order[i]] > g.DiscussionUrgency[order[j]] })
	g.DiscussionUrgency = nil
	for _, name := range order {
		g.Queue = append(g.Queue, action{Type: "speech", Player: name, Discussion: discussion})
	}
	next := "propose"
	if discussion == "proposal" {
		next = "revise"
	}
	g.Queue = append(g.Queue, action{Type: next, Player: g.Players[g.Leader].ID})
}

func (g *game) scheduleVote() {
	g.Phase = "voting"
	for _, p := range g.Players {
		g.Queue = append(g.Queue, action{Type: "vote", Player: p.ID})
	}
	g.Queue = append(g.Queue, action{Type: "resolve-vote"})
}

func (g *game) emitProposal(player string, team []string, kind, description, reason string) event {
	e := g.emit(event{Type: kind, Player: player, Team: team, Text: strings.TrimSpace(player + " " + description + " " + strings.Join(team, ", ") + ". " + reason)})
	if kind == "proposal" {
		g.Proposals = append(g.Proposals, e)
	}
	return e
}

func (g *game) checkpoints(e event, kind string) []action {
	if g.PromptVersion == avalonPrompt {
		return nil // v3 freezes its surveys in emit
	}
	if (g.Config.BeliefSurveys != nil && !*g.Config.BeliefSurveys) || (kind != "mission" && !g.Config.DetailedAnalysis) {
		return nil
	}
	result := make([]action, 0, len(g.Players))
	for _, p := range g.Players {
		a := action{Type: "survey", Player: p.ID, Checkpoint: e.ID, CheckpointType: kind, SurveyMission: e.Mission}
		if g.AvalonAsync {
			g.AvalonJobs = append(g.AvalonJobs, avalonSurveyJob{Action: a, Events: len(g.Events), Cards: len(g.Missions), Leader: g.Leader})
		} else {
			result = append(result, a)
		}
	}
	return result
}

func (g *game) teamSize() int { return missionSizes[len(g.Players)][g.Mission-1] }
func (g *game) failThreshold() int {
	if g.Mission == 4 && len(g.Players) >= 7 {
		return 2
	}
	return 1
}

func (g *game) finish(winner, reason string) {
	g.Winner, g.Status, g.Phase, g.Queue = winner, "completed", "finished", nil
	if g.AvalonAsync && g.avalonOpenSurvey() >= 0 {
		g.Status = "collecting-surveys"
	}
	g.emit(event{Type: "result", Winner: winner, Text: map[string]string{"good": "Good", "evil": "Evil"}[winner] + " wins: " + reason + "."})
}

func (g *game) scheduleMission() {
	g.Phase = "mission"
	for _, p := range g.PendingTeam {
		g.Queue = append(g.Queue, action{Type: "mission", Player: p})
	}
	g.Queue = append(g.Queue, action{Type: "resolve-mission"})
}

type decision struct {
	Urgency        *int               `json:"urgency,omitempty"`
	Text           *string            `json:"text,omitempty"`
	IntendedTarget *string            `json:"intendedTarget"`
	YieldTo        *string            `json:"yieldTo,omitempty"`
	Team           []string           `json:"team,omitempty"`
	Reason         string             `json:"reason,omitempty"`
	Approve        *bool              `json:"approve,omitempty"`
	Succeed        *bool              `json:"succeed,omitempty"`
	Target         string             `json:"target,omitempty"`
	Beliefs        []belief           `json:"beliefs,omitempty"`
	Perceived      map[string]float64 `json:"perceivedRoleProbabilities,omitempty"`
	PerceivedRole  map[string]float64 `json:"perceivedRole,omitempty"`
	IntendedVote   string             `json:"intendedVote,omitempty"`
}

func (d decision) text() string {
	if d.Text == nil {
		return ""
	}
	return *d.Text
}

func (g *game) apply(a action, d decision) {
	if g.PromptVersion == avalonPrompt && a.Type != "survey" {
		g.applyPolling(a, d)
		return
	}
	switch a.Type {
	case "urgency":
		if g.DiscussionUrgency == nil {
			g.DiscussionUrgency = make(map[string]int, len(g.Players))
		}
		g.DiscussionUrgency[a.Player] = *d.Urgency
	case "resolve-discussion":
		g.orderDiscussion(a.Discussion)
	case "speech":
		e := g.emit(event{Type: "speech", Phase: a.Discussion, Player: a.Player, Text: d.text(), IntendedTarget: d.IntendedTarget})
		g.prepend(g.checkpoints(e, "speech")...)
	case "propose":
		g.PendingTeam, g.Votes = d.Team, nil
		if g.PromptVersion == v2AvalonPrompt {
			e := g.emitProposal(a.Player, d.Team, "draft-proposal", "proposes", d.Reason)
			g.scheduleUrgency("proposal")
			g.prepend(g.checkpoints(e, "draft-proposal")...)
			return
		}
		e := g.emitProposal(a.Player, d.Team, "proposal", "proposes", d.Reason)
		if g.RejectedTeams >= 4 {
			approved := true
			g.emit(event{Type: "team-vote", Approved: &approved, Automatic: true, Text: "The team is sent automatically after four consecutive rejections."})
			g.scheduleMission()
		} else {
			g.scheduleVote()
		}
		g.prepend(g.checkpoints(e, "proposal")...)
	case "revise":
		description := "confirms"
		if d.Team != nil && !sameTeam(d.Team, g.PendingTeam) {
			g.PendingTeam = d.Team
			description = "revises the team to"
		}
		e := g.emitProposal(a.Player, g.PendingTeam, "proposal", description, d.Reason)
		g.scheduleVote()
		g.prepend(g.checkpoints(e, "proposal")...)
	case "vote":
		g.Votes = append(g.Votes, ballot{Player: a.Player, Approve: *d.Approve})
	case "resolve-vote":
		yes := 0
		for _, v := range g.Votes {
			if v.Approve {
				yes++
			}
		}
		approved := yes*2 > len(g.Players)
		result := "rejected"
		if approved {
			result = "approved"
		}
		e := g.emit(event{Type: "team-vote", Approved: &approved, Team: slices.Clone(g.PendingTeam), Votes: slices.Clone(g.Votes), Text: fmt.Sprintf("Team %s (%d approve, %d reject).", result, yes, len(g.Players)-yes)})
		if approved {
			g.scheduleMission()
			return
		}
		g.RejectedTeams++
		if g.AvalonAsync {
			g.checkpoints(e, "team-vote")
		}
		if g.PromptVersion == v2AvalonPrompt && g.RejectedTeams == 5 {
			g.finish("evil", "five teams were rejected for the same mission")
			return
		}
		g.Leader = (g.Leader + 1) % len(g.Players)
		if g.PromptVersion == v2AvalonPrompt {
			g.scheduleProposal()
		} else {
			g.discussion()
		}
		if !g.AvalonAsync {
			g.prepend(g.checkpoints(e, "team-vote")...)
		}
	case "mission":
		g.Missions = append(g.Missions, missionCard{Player: a.Player, Mission: g.Mission, Succeed: *d.Succeed})
	case "resolve-mission":
		fails := 0
		for _, card := range g.Missions {
			if card.Mission == g.Mission && !card.Succeed {
				fails++
			}
		}
		outcome, verb := "failure", "fails"
		if fails < g.failThreshold() {
			g.Successes++
			outcome, verb = "success", "succeeds"
		} else {
			g.Failures++
		}
		e := g.emit(event{Type: "mission-result", Team: slices.Clone(g.PendingTeam), Outcome: outcome, Fails: &fails, Text: fmt.Sprintf("Mission %d %s (%d fail cards).", g.Mission, verb, fails)})
		if g.AvalonAsync {
			g.checkpoints(e, "mission")
		}
		g.RejectedTeams = 0
		switch {
		case g.Successes == 3:
			g.Phase = "assassination"
			for _, p := range g.Players {
				if p.Role == "Assassin" {
					g.prepend(action{Type: "assassinate", Player: p.ID})
				}
			}
		case g.Failures == 3:
			g.Phase = "final-survey"
			g.prepend(action{Type: "finish-evil"})
		default:
			g.Mission++
			g.Leader = (g.Leader + 1) % len(g.Players)
			g.discussion()
		}
		if !g.AvalonAsync {
			g.prepend(g.checkpoints(e, "mission")...)
		}
	case "survey":
		perceived := d.Perceived
		if d.PerceivedRole != nil {
			perceived = d.PerceivedRole
		}
		g.Surveys = append(g.Surveys, survey{Player: a.Player, Checkpoint: a.Checkpoint, CheckpointType: a.CheckpointType, Mission: a.SurveyMission,
			Beliefs: d.Beliefs, Perceived: perceived, IntendedVote: d.IntendedVote, Time: time.Now().UTC()})
	case "assassinate":
		g.AssassinTarget = d.Target
		g.emit(event{Type: "assassination", Player: a.Player, Target: d.Target, Text: "The Assassin names " + d.Target + "."})
		target, _ := g.find(d.Target)
		if target.Role == "Merlin" {
			g.finish("evil", "Merlin was identified")
		} else {
			g.finish("good", "the Assassin missed Merlin")
		}
	case "finish-evil":
		g.finish("evil", "three missions failed")
	}
}

func (g *game) step(ctx context.Context, models *generators) error {
	if g.Status == "completed" {
		return nil
	}
	if g.Game == "mafia" {
		return g.stepMafia(ctx, models)
	}
	if g.AvalonAsync {
		return g.stepAvalonBatch(ctx, models)
	}
	if len(g.Queue) == 0 {
		return errors.New("no scheduled action")
	}
	a := g.Queue[0]
	a.Mission = g.Mission
	if a.SurveyMission != 0 {
		a.Mission = a.SurveyMission
	}
	g.Status, g.Error = "ready", ""
	if a.Player == "" {
		g.Queue = g.Queue[1:]
		g.apply(a, decision{})
		return nil
	}
	p, ok := g.find(a.Player)
	if !ok {
		return errors.New("unknown scheduled player")
	}
	attempts := 1
	if a.Type == "survey" {
		attempts = 3
	}
	out, err := g.askAvalon(ctx, models, classGame, false, g.avalonRequest(a, p), attempts)
	if err != nil {
		if a.Type != "survey" || !g.Config.DetailedAnalysis || !errors.Is(err, errAvalonDecision) {
			return err
		}
		g.SkippedSurveys = append(g.SkippedSurveys, a)
	}
	g.Queue = g.Queue[1:]
	if err == nil {
		g.apply(a, out)
	}
	return nil
}

func decodeDecision(raw string, value *decision) error {
	return decodeObject(raw, value)
}

func decodeObject(raw string, value any) error {
	clean := strings.TrimSpace(raw)
	if strings.HasPrefix(clean, "\x60\x60\x60") {
		if _, after, ok := strings.Cut(clean, "\n"); ok {
			clean = strings.TrimSuffix(strings.TrimSpace(after), "\x60\x60\x60")
		}
	}
	if !strings.HasPrefix(clean, "{") || json.Unmarshal([]byte(clean), value) != nil {
		return errors.New("model did not return a valid decision object")
	}
	return nil
}

func (g *game) roleKeys() []string {
	var keys []string
	for _, role := range g.Config.Roles {
		if !slices.Contains(keys, role) {
			keys = append(keys, role)
		}
	}
	return keys
}

func sameTeam(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(id string) bool { return !slices.Contains(b, id) })
}

func knownEvilTeammate(p, q player) bool {
	return evil(p.Role) && p.Role != "Oberon" && evil(q.Role) && q.Role != "Oberon" && q.ID != p.ID
}

func (g *game) assassinCandidates(p player) []string {
	names := []string{}
	for _, q := range g.Players {
		if q.ID != p.ID && !knownEvilTeammate(p, q) {
			names = append(names, q.ID)
		}
	}
	return names
}

var errAvalonDecision = errors.New("invalid Avalon response")

func (g *game) validate(a action, p player, d *decision) error {
	if g.PromptVersion == avalonPrompt {
		switch a.Type {
		case "urgency", "speech", "survey":
			return g.validatePolling(a, p, d)
		}
	}
	ok := false
	switch a.Type {
	case "urgency":
		ok = d.Urgency != nil && *d.Urgency >= 0 && *d.Urgency <= 100
	case "speech":
		ok = strings.TrimSpace(d.text()) != "" && len(d.text()) <= 2000
		if d.IntendedTarget != nil {
			_, valid := g.find(*d.IntendedTarget)
			ok = ok && valid && *d.IntendedTarget != p.ID
		}
	case "propose", "revise":
		keep := a.Type == "revise" && d.Team == nil
		ok = keep || (len(d.Team) == g.teamSize() && (g.PromptVersion == legacyAvalonPrompt || strings.TrimSpace(d.Reason) != ""))
		seen := make(map[string]bool)
		for _, id := range d.Team {
			_, valid := g.find(id)
			ok = ok && valid && !seen[id]
			seen[id] = true
		}
	case "vote":
		ok = d.Approve != nil
	case "mission":
		ok = d.Succeed != nil && (*d.Succeed || evil(p.Role))
	case "assassinate":
		ok = slices.Contains(g.assassinCandidates(p), d.Target)
	case "survey":
		keys := g.roleKeys()
		ok = len(d.Beliefs) == len(g.Players)-1 && (!g.Config.DetailedAnalysis || distribution(d.Perceived, keys))
		seen := make(map[string]bool)
		for _, row := range d.Beliefs {
			_, valid := g.find(row.Player)
			ok = ok && valid && row.Player != p.ID && !seen[row.Player] && distribution(row.Probabilities, keys)
			seen[row.Player] = true
		}
	}
	if !ok {
		return fmt.Errorf("invalid %s response: %w", a.Type, errAvalonDecision)
	}
	return nil
}

func distribution(values map[string]float64, keys []string) bool {
	if len(values) != len(keys) {
		return false
	}
	sum := 0.0
	for _, key := range keys {
		value, ok := values[key]
		if !ok || value < 0 || value > 1 {
			return false
		}
		sum += value
	}
	return math.Abs(sum-1) <= .001
}
