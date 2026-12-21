package main

import (
	"encoding/json"
	"math"
	"slices"
	"sort"
	"time"
)

const (
	initialElo = 1500
	eloK       = 32
	eloScale   = 400
)

type ratingRow struct {
	modelGroupKey
	Side        string  `json:"side,omitempty"`
	Rating      float64 `json:"rating"`
	Seats       int     `json:"seats"`
	Games       int     `json:"games"`
	Wins        int     `json:"wins"`
	Appearances int     `json:"appearances"`
	RatedGames  int     `json:"ratedGames"`
}

type ratingCohort struct {
	Reasoning        []string     `json:"reasoning,omitempty"`
	PlayerCount      int          `json:"playerCount"`
	Roles            []string     `json:"roles"`
	PromptVersion    string       `json:"promptVersion"`
	DetailedAnalysis bool         `json:"detailedAnalysis"`
	Games            []string     `json:"games"`
	Ratings          []*ratingRow `json:"ratings"`
	Individual       []*ratingRow `json:"individual"`
}

type ratingSeat struct {
	identity modelIdentity
	role     string
	side     string
}

type ratingGame struct {
	id, winner string
	finished   time.Time
	seats      []ratingSeat
	cohort     string
}

func (s ratingSeat) key(scope string) modelGroupKey {
	key := modelGroupKey{modelIdentity: s.identity}
	switch scope {
	case "role":
		key.Role = s.role
	case "side":
		key.Role = s.side
	}
	return key
}

type ratings map[modelGroupKey]*ratingRow

func (r ratings) initialize(seat ratingSeat, scope string) {
	key := seat.key(scope)
	if r[key] != nil {
		return
	}
	row := &ratingRow{modelGroupKey: key, Rating: initialElo}
	if scope != "solo" {
		row.Side = seat.side
	}
	if scope == "side" {
		row.Role = ""
	}
	r[key] = row
}

func (r ratings) sorted() []*ratingRow {
	rows := make([]*ratingRow, 0, len(r))
	for _, key := range sortedModelKeys(r) {
		rows = append(rows, r[key])
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Rating > rows[j].Rating })
	return rows
}

func expectedElo(rating, opponent float64) float64 {
	return 1 / (1 + math.Pow(10, (opponent-rating)/eloScale))
}

func rateMatchedGame(g ratingGame, byRole, bySide ratings) {
	beforeRole, beforeSide := map[modelGroupKey]float64{}, map[modelGroupKey]float64{}
	roleSum, sideSum := map[string]float64{}, map[string]float64{}
	size := map[string]int{}
	for _, s := range g.seats {
		byRole.initialize(s, "role")
		bySide.initialize(s, "side")
		roleKey, sideKey := s.key("role"), s.key("side")
		beforeRole[roleKey], beforeSide[sideKey] = byRole[roleKey].Rating, bySide[sideKey].Rating
		roleSum[s.side] += beforeRole[roleKey]
		sideSum[s.side] += beforeSide[sideKey]
		size[s.side]++
	}
	ev := expectedElo(roleSum["evil"]/float64(size["evil"]), roleSum["good"]/float64(size["good"]))
	delta := eloK * (binary(g.winner == "evil") - ev)
	seen := make(map[modelGroupKey]bool)
	for _, s := range g.seats {
		opponent := "evil"
		sideDelta := -delta
		if s.side == "evil" {
			opponent, sideDelta = "good", delta
		}
		won := s.side == g.winner
		key := s.key("role")
		role := byRole[key]
		role.Rating += sideDelta / float64(size[s.side])
		role.Seats++
		if !seen[key] {
			role.Games++
			role.Wins += int(binary(won))
			seen[key] = true
		}
		key = s.key("side")
		side := bySide[key]
		otherMean := sideSum[opponent] / float64(size[opponent])
		side.Rating += eloK * (binary(won) - expectedElo(beforeSide[key], otherMean))
		side.Appearances++
		side.Wins += int(binary(won))
	}
}

func rateSoloGame(g ratingGame, solo ratings) {
	deltas := make(map[modelGroupKey][]float64)
	for _, s := range g.seats {
		solo.initialize(s, "solo")
		row := solo[s.key("solo")]
		row.Appearances++
		row.Wins += int(binary(s.side == g.winner))
	}
	for _, good := range g.seats {
		if good.side != "good" {
			continue
		}
		a := good.key("solo")
		for _, bad := range g.seats {
			b := bad.key("solo")
			if bad.side != "evil" || a == b {
				continue
			}
			delta := eloK * (binary(g.winner == "good") - expectedElo(solo[a].Rating, solo[b].Rating))
			deltas[a], deltas[b] = append(deltas[a], delta), append(deltas[b], -delta)
		}
	}
	for key, values := range deltas {
		sum := 0.0
		for _, delta := range values {
			sum += delta
		}
		solo[key].Rating += sum / float64(len(values))
		solo[key].RatedGames++
	}
}

func avalonRatings(inputs []game) map[string]any {
	type cohort struct {
		ratingCohort
		role, side ratings
	}
	byProtocol := make(map[string]*cohort)
	cohorts := make([]*ratingCohort, 0)
	excluded := make([]map[string]string, 0)
	games := make([]ratingGame, 0, len(inputs))
	for _, g := range inputs {
		if !g.liveAvalonResult() {
			excluded = append(excluded, map[string]string{"id": g.ID, "reason": "not a completed live game"})
			continue
		}
		ids := g.modelIdentities()
		seats := make([]ratingSeat, 0, len(g.Players))
		roles := make([]string, 0, len(g.Players))
		good := 0
		for _, p := range g.Players {
			id := ids[p.ID]
			if id.Provider == "" || id.Model == "" || id.Mode == "" || id.Model == "CLI default" {
				break
			}
			side := "evil"
			if !evil(p.Role) {
				side = "good"
				good++
			}
			seats = append(seats, ratingSeat{id, p.Role, side})
			roles = append(roles, p.Role)
		}
		if len(seats) != len(g.Players) || good == 0 || good == len(seats) {
			excluded = append(excluded, map[string]string{"id": g.ID, "reason": "model identity or team unavailable"})
			continue
		}
		slices.Sort(roles)
		prompt := g.PromptVersion
		if prompt == "" {
			prompt = "unknown"
		}
		protocol := ratingCohort{PlayerCount: len(g.Players), Roles: roles, PromptVersion: prompt, DetailedAnalysis: g.Config.DetailedAnalysis}
		settings := make(map[string]bool)
		for _, seat := range seats {
			if seat.identity.ReasoningLevel != "default" {
				settings[seat.identity.Provider+"/"+seat.identity.Model+" "+seat.identity.ReasoningLevel] = true
			}
		}
		for setting := range settings {
			protocol.Reasoning = append(protocol.Reasoning, setting)
		}
		slices.Sort(protocol.Reasoning)
		key, _ := json.Marshal(protocol)
		if byProtocol[string(key)] == nil {
			group := &cohort{ratingCohort: protocol, role: ratings{}, side: ratings{}}
			byProtocol[string(key)] = group
			cohorts = append(cohorts, &group.ratingCohort)
		}
		_, _, finished := g.browserMetrics(nil)
		games = append(games, ratingGame{g.ID, g.Winner, finished, seats, string(key)})
	}
	sort.Slice(games, func(i, j int) bool {
		if games[i].finished.Equal(games[j].finished) {
			return games[i].id < games[j].id
		}
		return games[i].finished.Before(games[j].finished)
	})
	solo := ratings{}
	for _, g := range games {
		group := byProtocol[g.cohort]
		group.Games = append(group.Games, g.id)
		rateMatchedGame(g, group.role, group.side)
		rateSoloGame(g, solo)
	}
	for _, group := range byProtocol {
		group.Ratings, group.Individual = group.role.sorted(), group.side.sorted()
	}
	return map[string]any{
		"version": "avalon-cohort-metrics-v2", "parameters": map[string]int{"initial": initialElo, "k": eloK, "scale": eloScale},
		"cohorts": cohorts, "solo": solo.sorted(), "excluded": excluded,
	}
}
