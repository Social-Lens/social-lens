package main

import (
	"net/http"
	"sort"
	"time"
)

type routerUsage struct {
	Cost     float64 `json:"cost"`
	Reported int     `json:"reported"`
	Calls    int     `json:"calls"`
}

type browserUsage struct {
	Connection    connection     `json:"connection"`
	ResolvedModel string         `json:"resolvedModel"`
	Usage         map[string]any `json:"usage"`
}

type aggregateGame struct {
	ID             string                        `json:"id"`
	Label          string                        `json:"label"`
	Finished       time.Time                     `json:"finished"`
	Winner         string                        `json:"winner"`
	Metrics        map[string]any                `json:"metrics"`
	Measures       map[string]measure            `json:"measures"`
	ModelBreakdown map[string][]avalonModelGroup `json:"modelBreakdown"`
	Players        int                           `json:"players"`
	PlayersWon     int                           `json:"playersWon"`
	Approval       approvalCount                 `json:"approval"`
	OpenRouter     routerUsage                   `json:"openRouter"`
}

type missionScores struct {
	Mission            int     `json:"mission"`
	RoleIdentification measure `json:"roleIdentification"`
	MultiRoleBrier     measure `json:"multiRoleBrier"`
}

type roleBeliefScores struct {
	Role          string             `json:"role"`
	Reports       int                `json:"reports"`
	Probabilities map[string]measure `json:"probabilities"`
}

func addMeasure(a, b measure) measure {
	out := measure{Numerator: a.Numerator + b.Numerator, Denominator: a.Denominator + b.Denominator, AvailableRows: a.AvailableRows + b.AvailableRows}
	if out.Denominator > 0 {
		out.Value = number(out.Numerator / float64(out.Denominator))
	}
	return out
}

func observed(value *float64) measure {
	if value == nil {
		return measure{AvailableRows: 1}
	}
	return measure{Numerator: *value, Denominator: 1, AvailableRows: 1, Value: value}
}

// usage lists every call's model and usage, from the inline traces of an
// older game or the call summaries of a game with a call log.
func (g *game) usage() []browserUsage {
	out := make([]browserUsage, 0, len(g.Traces)+len(g.Calls))
	for _, t := range g.Traces {
		out = append(out, browserUsage{connection{Provider: t.Connection.Provider, Model: t.Connection.Model}, t.ResolvedModel, t.Usage})
	}
	for _, c := range g.Calls {
		model := c.Model
		if p, ok := g.find(c.Action.Player); ok && p.Connection.Model != "" {
			model = p.Connection.Model
		}
		out = append(out, browserUsage{connection{Provider: c.Provider, Model: model}, c.Model, c.Usage})
	}
	return out
}

func (a *api) avalonAggregate(w http.ResponseWriter, r *http.Request) {
	games := make([]aggregateGame, 0)
	wins := map[string]int{"good": 0, "evil": 0}
	approval := approvalCount{}
	metrics := map[string]int{"calls": 0, "speeches": 0, "proposals": 0, "missionSuccesses": 0, "rounds": 0, "surveys": 0, "skippedSurveys": 0}
	usageTraces := make([]browserUsage, 0)
	openRouter := routerUsage{}
	analysis := avalonBrowserAnalysis{map[string]browserMeasure{}, map[string][]avalonModelGroup{"models": {}, "byRole": {}}}
	allModels := map[string]map[modelGroupKey]avalonModelGroup{"models": {}, "byRole": {}}
	missionTotals := make(map[int]missionScores)
	roleTotals := make(map[string]roleBeliefScores)
	for _, g := range a.avalonSnapshotGames() {
		if !g.liveAvalonResult() {
			continue
		}
		rows := make(map[string][]observation)
		scores := g.avalonObservations(rows)
		gameMetrics, votes, ended := g.browserMetrics(scores)
		detail := g.browserAnalysis(scores, rows)
		entry := aggregateGame{
			ID: g.ID, Label: g.browserLabel(), Finished: ended, Winner: g.Winner, Players: len(g.Players),
			Metrics: gameMetrics, Measures: scores, ModelBreakdown: detail.ModelBreakdown, Approval: votes,
		}
		wins[g.Winner]++
		approval.Total += votes.Total
		approval.Approved += votes.Approved
		for key := range metrics {
			metrics[key] += gameMetrics[key].(int)
		}
		for key, m := range detail.Measures {
			m.measure = addMeasure(analysis.Measures[key].measure, m.measure)
			m.Rows = nil
			analysis.Measures[key] = m
		}
		for _, row := range rows["roleIdentification"] {
			m := missionTotals[row.Mission]
			m.Mission = row.Mission
			m.RoleIdentification = addMeasure(m.RoleIdentification, observed(row.Score))
			missionTotals[row.Mission] = m
		}
		for _, row := range rows["multiRoleBrier"] {
			m := missionTotals[row.Mission]
			m.Mission = row.Mission
			m.MultiRoleBrier = addMeasure(m.MultiRoleBrier, observed(row.Score))
			missionTotals[row.Mission] = m
			if row.RoleProbabilities == nil {
				continue
			}
			role := roleTotals[row.ActualRole]
			if role.Probabilities == nil {
				role = roleBeliefScores{Role: row.ActualRole, Probabilities: make(map[string]measure)}
			}
			role.Reports++
			for key, p := range row.RoleProbabilities {
				role.Probabilities[key] = addMeasure(role.Probabilities[key], observed(&p))
			}
			roleTotals[row.ActualRole] = role
		}
		for kind, groups := range detail.ModelBreakdown {
			for i, group := range groups {
				groups[i].Seats = nil
				if kind == "models" {
					entry.PlayersWon += *group.Wins
				}
				total, ok := allModels[kind][group.modelGroupKey]
				if !ok {
					total = avalonModelGroup{modelGroupKey: group.modelGroupKey, Wins: new(int), Measures: make(map[string]measure)}
				}
				*total.Wins += *group.Wins
				total.SeatCount += group.SeatCount
				for key, m := range group.Measures {
					total.Measures[key] = addMeasure(total.Measures[key], m)
				}
				allModels[kind][group.modelGroupKey] = total
			}
		}
		for _, t := range g.usage() {
			usageTraces = append(usageTraces, t)
			if t.Connection.Provider != "openrouter" {
				continue
			}
			entry.OpenRouter.Calls++
			if cost, ok := t.Usage["cost"].(float64); ok && cost >= 0 {
				entry.OpenRouter.Cost += cost
				entry.OpenRouter.Reported++
			}
		}
		openRouter.Calls += entry.OpenRouter.Calls
		openRouter.Reported += entry.OpenRouter.Reported
		openRouter.Cost += entry.OpenRouter.Cost
		games = append(games, entry)
	}
	sort.Slice(games, func(i, j int) bool {
		if games[i].Finished.Equal(games[j].Finished) {
			return games[i].ID < games[j].ID
		}
		return games[i].Finished.Before(games[j].Finished)
	})
	for kind, groups := range allModels {
		for _, key := range sortedModelKeys(groups) {
			analysis.ModelBreakdown[kind] = append(analysis.ModelBreakdown[kind], groups[key])
		}
	}
	missions := make([]missionScores, 0, len(missionTotals))
	for _, m := range missionTotals {
		missions = append(missions, m)
	}
	sort.Slice(missions, func(i, j int) bool { return missions[i].Mission < missions[j].Mission })
	roleBeliefs := make([]roleBeliefScores, 0, len(roleTotals))
	for _, role := range roleTotals {
		roleBeliefs = append(roleBeliefs, role)
	}
	sort.Slice(roleBeliefs, func(i, j int) bool { return roleBeliefs[i].Role < roleBeliefs[j].Role })
	if r.URL.Path == "/api/avalon/all/export" {
		w.Header().Set("Content-Disposition", "attachment; filename=avalon-all-games.json")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"games": games, "wins": wins, "approval": approval, "metrics": metrics, "usageTraces": usageTraces,
		"openRouter": openRouter, "analysis": analysis, "missions": missions, "roleBeliefs": roleBeliefs,
	})
}
