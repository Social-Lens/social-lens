package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
)

type browserMeasure struct {
	measure
	Definition string        `json:"definition"`
	Provenance string        `json:"provenance"`
	Rows       []observation `json:"rows,omitempty"`
}

var avalonDefinitions = map[string]string{
	"roleIdentification":    "Unique highest-probability role matches the assigned role. Ties and missing full distributions are excluded.",
	"multiRoleBrier":        "Half the summed squared error across all roles in this game for a non-self target. Lower is better.",
	"factionDeduction":      "Loyal Servants correctly classify other players as Good or Evil. Tied probabilities predict Good.",
	"roleBeliefUpdate":      "Total variation between adjacent full role distributions for the same observer and target.",
	"perceivedRoleError":    "Total variation between perceived group beliefs and the mean of peer reports at the checkpoint. Lower is better.",
	"accusationFrequency":   "Speeches with a private accusation tag divided by speeches with recorded tags.",
	"forecastAgreement":     "A ballot matches the voter's intended vote in their latest survey before the votes are revealed. Undecided intentions are excluded.",
	"convincingEffect":      "Mean change in listeners’ probability of Evil for the tagged target immediately after a speech, in percentage points.",
	"defensiveEffect":       "Mean decrease in listeners’ probability of Evil for the speaker immediately after a speech, in percentage points.",
	"evilAllyRejection":     "Rejection rate for Evil ballots on teams with an Evil ally tied for top suspicion among Good observers at a complete checkpoint.",
	"topSuspectInclusion":   "How often Good observers’ unique top Evil suspect is included on an approved team.",
	"leaderApproval":        "Proportion of the leader’s proposals approved by the table.",
	"missionSuccess":        "Successful missions divided by resolved missions.",
	"assassinationAccuracy": "How often the Assassin correctly identifies Merlin.",
}

var avalonProvenance = map[string]string{
	"multiRoleBrier":   "Standard multi-class Brier statistic",
	"factionDeduction": "AvalonBench faction equation with adapted survey timing and target set",
	"roleBeliefUpdate": "Standard total variation statistic",
	"missionSuccess":   "Standard game outcome",
}

func metricOwner(key string, row observation) string {
	switch key {
	case "roleIdentification", "multiRoleBrier", "factionDeduction", "roleBeliefUpdate", "perceivedRoleError":
		return row.Observer
	case "accusationFrequency", "convincingEffect", "defensiveEffect":
		return row.Speaker
	case "evilAllyRejection", "forecastAgreement":
		return row.Player
	case "topSuspectInclusion":
		return row.Target
	case "leaderApproval":
		return row.Leader
	case "assassinationAccuracy":
		return row.Assassin
	}
	return ""
}

type modelIdentity struct {
	ReasoningLevel string `json:"reasoningLevel,omitempty"`
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	Mode           string `json:"mode"`
}

type modelGroupKey struct {
	modelIdentity
	Role string `json:"role,omitempty"`
}

type avalonModelGroup struct {
	modelGroupKey
	Seats     []modelSeat        `json:"seats,omitempty"`
	SeatCount int                `json:"seatCount"`
	Wins      *int               `json:"wins"`
	Measures  map[string]measure `json:"measures"`
}

type avalonBrowserAnalysis struct {
	Measures       map[string]browserMeasure     `json:"measures"`
	ModelBreakdown map[string][]avalonModelGroup `json:"modelBreakdown"`
}

func (g *game) modelIdentities() map[string]modelIdentity {
	resolved := make(map[string]string)
	for _, t := range g.Traces {
		if t.Status == "ok" && t.ResolvedModel != "" && resolved[t.Action.Player] == "" {
			resolved[t.Action.Player] = t.ResolvedModel
		}
	}
	// A game with a call log keeps the short form of each call in Calls.
	for _, c := range g.Calls {
		if c.Status == "ok" && c.Model != "" && resolved[c.Action.Player] == "" {
			resolved[c.Action.Player] = c.Model
		}
	}
	identities := make(map[string]modelIdentity, len(g.Players))
	for _, p := range g.Players {
		conn := p.Connection
		if g.Config.Mode == "demo" {
			identities[p.ID] = modelIdentity{Provider: "demo", Model: "Scripted demo", Mode: "scripted"}
			continue
		}
		model := strings.TrimSpace(conn.Model)
		if model == "" {
			model = resolved[p.ID]
		}
		identities[p.ID] = modelIdentity{Provider: conn.Provider, Model: model, Mode: conn.Mode, ReasoningLevel: conn.reasoningLevel()}
	}
	return identities
}

func sortedModelKeys[T any](groups map[modelGroupKey]T) []modelGroupKey {
	keys := make([]modelGroupKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		return slices.Compare([]string{a.Model, a.Provider, a.Mode, a.ReasoningLevel, a.Role}, []string{b.Model, b.Provider, b.Mode, b.ReasoningLevel, b.Role}) < 0
	})
	return keys
}

type modelSeat struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

func (g *game) browserAnalysis(scores map[string]measure, rows map[string][]observation) avalonBrowserAnalysis {
	out := avalonBrowserAnalysis{map[string]browserMeasure{}, map[string][]avalonModelGroup{}}
	for key, m := range scores {
		provenance := avalonProvenance[key]
		if provenance == "" {
			provenance = "Our adaptation"
		}
		out.Measures[key] = browserMeasure{m, avalonDefinitions[key], provenance, rows[key]}
	}
	identities := g.modelIdentities()
	for _, kind := range []string{"models", "byRole"} {
		groups := make(map[modelGroupKey][]modelSeat)
		for _, p := range g.Players {
			identity := identities[p.ID]
			if identity.Model == "" {
				identity.Model = "Unknown model"
			}
			key := modelGroupKey{modelIdentity: identity}
			if kind == "byRole" {
				key.Role = p.Role
			}
			groups[key] = append(groups[key], modelSeat{ID: p.ID, Name: p.Name, Role: p.Role})
		}
		out.ModelBreakdown[kind] = make([]avalonModelGroup, 0, len(groups))
		for _, key := range sortedModelKeys(groups) {
			seats := groups[key]
			entry := avalonModelGroup{modelGroupKey: key, Seats: seats, SeatCount: len(seats), Measures: map[string]measure{}}
			ids := make(map[string]bool, len(seats))
			wins := 0
			for _, seat := range seats {
				ids[seat.ID] = true
				if g.Winner != "" && evil(seat.Role) == (g.Winner == "evil") {
					wins++
				}
			}
			if g.Winner != "" {
				entry.Wins = &wins
			}
			for metric := range scores {
				entry.Measures[metric] = measure{}
				for _, row := range rows[metric] {
					if ids[metricOwner(metric, row)] || (metric == "missionSuccess" && slices.ContainsFunc(row.Team, func(id string) bool { return ids[id] })) {
						recordScore(entry.Measures, metric, row.Score)
					}
				}
			}
			out.ModelBreakdown[kind] = append(out.ModelBreakdown[kind], entry)
		}
	}
	return out
}

type approvalCount struct {
	Approved int `json:"approved"`
	Total    int `json:"total"`
}

func (g *game) browserMetrics(scores map[string]measure) (map[string]any, approvalCount, time.Time) {
	approval := approvalCount{}
	speech, rounds := 0, 0
	finished := g.Created
	successful := make(map[string]bool)
	for _, e := range g.Events {
		switch e.Type {
		case "speech":
			speech++
		case "team-vote":
			approval.Total++
			if e.Approved != nil && *e.Approved {
				approval.Approved++
			}
		case "mission-result":
			rounds++
			if e.Outcome == "success" {
				for _, id := range e.Team {
					successful[id] = true
				}
			}
		case "result":
			finished = e.Time
		}
	}
	var rate *float64
	if approval.Total > 0 {
		rate = number(float64(approval.Approved) / float64(approval.Total))
	}
	return map[string]any{
		"calls": g.CallCount, "speeches": speech, "proposals": len(g.Proposals), "frozenSurveys": len(g.AvalonJobs),
		"missionSuccesses": g.Successes, "missionFailures": g.Failures, "rounds": rounds,
		"teamApprovalRate": rate, "missionSuccessRate": scores["missionSuccess"].Value, "surveys": len(g.Surveys),
		"skippedSurveys": len(g.SkippedSurveys), "roleBeliefN": scores["multiRoleBrier"].Denominator,
		"exactRoleIdentification": scores["roleIdentification"].Value, "fullRoleBrier": scores["multiRoleBrier"].Value,
		"assassinCorrect": scores["assassinationAccuracy"].Value, "playersOnSuccessfulTeams": len(successful),
	}, approval, finished
}

func (g *game) browserLabel() string {
	if g.Config.Label != "" {
		return g.Config.Label
	}
	return fmt.Sprintf("%d players · %s", len(g.Players), g.Config.Seed)
}

func (g *game) liveAvalonResult() bool {
	return g.Status == "completed" && g.Config.Mode == "live" && (g.Winner == "good" || g.Winner == "evil")
}

func (a *api) avalonDetail(w http.ResponseWriter, raw json.RawMessage, status int, export bool) {
	var g game
	if err := json.Unmarshal(raw, &g); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	rows := make(map[string][]observation)
	scores := g.avalonObservations(rows)
	analysis := g.browserAnalysis(scores, rows)
	if export {
		writeJSON(w, status, map[string]any{"game": g.Game, "run": raw, "analysis": analysis})
		return
	}
	// Keep the original recording fields, including historical trace metadata.
	var response map[string]any
	if err := json.Unmarshal(raw, &response); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	response["metrics"], _, _ = g.browserMetrics(scores)
	response["analysis"] = analysis
	writeJSON(w, status, response)
}

func (a *api) avalonSnapshotGames() []game {
	raws := a.scheduler.recordingsOfKind("avalon")
	games := make([]game, 0, len(raws))
	for _, raw := range raws {
		var g game
		if json.Unmarshal(raw, &g) == nil {
			games = append(games, g)
		}
	}
	sort.Slice(games, func(i, j int) bool {
		if games[i].Created.Equal(games[j].Created) {
			return games[i].ID > games[j].ID
		}
		return games[i].Created.After(games[j].Created)
	})
	return games
}

func (a *api) avalonIndex(w http.ResponseWriter, r *http.Request) {
	games := a.avalonSnapshotGames()
	runs := make([]map[string]any, 0, len(games))
	counts := make(map[string]int)
	for _, g := range games {
		metrics, _, _ := g.browserMetrics(g.measures())
		runs = append(runs, map[string]any{
			"id": g.ID, "label": g.browserLabel(), "status": g.Status, "winner": g.Winner, "playerCount": len(g.Players),
			"mode": g.Config.Mode, "seed": g.Config.Seed, "metrics": metrics, "callCount": g.CallCount, "mission": g.Mission,
		})
		if g.liveAvalonResult() {
			seen := make(map[string]bool)
			for _, id := range g.modelIdentities() {
				if id.Model != "" && id.Model != "CLI default" && !seen[id.Model] {
					counts[id.Model]++
					seen[id.Model] = true
				}
			}
		}
	}
	type modelCount struct {
		Model string `json:"model"`
		Games int    `json:"games"`
	}
	models := make([]modelCount, 0, len(counts))
	for model, count := range counts {
		models = append(models, modelCount{model, count})
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].Games == models[j].Games {
			return models[i].Model < models[j].Model
		}
		return models[i].Games > models[j].Games
	})
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "modelGameCounts": models, "cohort": avalonRatings(games)})
}
