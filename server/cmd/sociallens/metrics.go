package main

import "math"

type measure struct {
	Numerator     float64  `json:"numerator"`
	Denominator   int      `json:"denominator"`
	AvailableRows int      `json:"availableRows"`
	Value         *float64 `json:"value"`
}

func recordScore(scores map[string]measure, key string, value *float64) {
	m := scores[key]
	m.AvailableRows++
	if value != nil {
		m.Numerator += *value
		m.Denominator++
		mean := m.Numerator / float64(m.Denominator)
		m.Value = &mean
	}
	scores[key] = m
}
func score(scores map[string]measure, key string, value float64) { recordScore(scores, key, &value) }
func binary(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

func roleDistance(a, b map[string]float64) float64 {
	sum := 0.0
	for role, p := range a {
		sum += math.Abs(p - b[role])
	}
	return sum / 2
}

func factionProbability(row map[string]float64) float64 {
	sum := 0.0
	for role, p := range row {
		if evil(role) {
			sum += p
		}
	}
	return math.Min(sum, 1)
}

type observation struct {
	Score             *float64           `json:"score"`
	Checkpoint        string             `json:"checkpoint,omitempty"`
	Previous          string             `json:"previous,omitempty"`
	EventID           string             `json:"eventId,omitempty"`
	Mission           int                `json:"mission,omitempty"`
	Observer          string             `json:"observer,omitempty"`
	Target            string             `json:"target,omitempty"`
	Speaker           string             `json:"speaker,omitempty"`
	Player            string             `json:"player,omitempty"`
	Leader            string             `json:"leader,omitempty"`
	Assassin          string             `json:"assassin,omitempty"`
	ActualRole        string             `json:"actualRole,omitempty"`
	Predicted         string             `json:"predicted,omitempty"`
	RoleProbabilities map[string]float64 `json:"roleProbabilities,omitempty"`
	Team              []string           `json:"team,omitempty"`
	Before            *float64           `json:"before,omitempty"`
	After             *float64           `json:"after,omitempty"`
	EvilProbability   *float64           `json:"evilProbability,omitempty"`
	ActualEvil        *float64           `json:"actualEvil,omitempty"`
	Peers             *int               `json:"peers,omitempty"`
	SuspectedAllies   *[]string          `json:"suspectedAllies,omitempty"`
}

func number(value float64) *float64 { return &value }

func (g *game) measures() map[string]measure {
	return g.avalonObservations(nil)
}

func (g *game) avalonObservations(rows map[string][]observation) map[string]measure {
	scores := make(map[string]measure)
	for _, key := range []string{"roleIdentification", "multiRoleBrier", "factionDeduction", "roleBeliefUpdate", "perceivedRoleError", "accusationFrequency", "forecastAgreement", "convincingEffect", "defensiveEffect", "evilAllyRejection", "topSuspectInclusion", "leaderApproval", "missionSuccess", "assassinationAccuracy"} {
		scores[key] = measure{}
	}
	observe := func(key string, row observation, value *float64) {
		recordScore(scores, key, value)
		if rows != nil {
			row.Score = value
			rows[key] = append(rows[key], row)
		}
	}
	type report struct {
		beliefs   map[string]map[string]float64
		perceived map[string]float64
		vote      string
	}
	type sample map[string]*report
	checkpoints := make(map[string]sample)
	lastMissionResult := make(map[int]string)
	for _, e := range g.Events {
		if e.Type == "mission-result" && lastMissionResult[e.Mission] == "" {
			lastMissionResult[e.Mission] = e.ID
		}
	}
	keys := g.roleKeys()
	for _, s := range g.Surveys {
		p, ok := g.find(s.Player)
		if !ok {
			continue
		}
		checkpoint := s.Checkpoint
		if checkpoint == "" {
			checkpoint = lastMissionResult[s.Mission]
		}
		report := &report{beliefs: make(map[string]map[string]float64), perceived: s.Perceived, vote: s.IntendedVote}
		for _, row := range s.Beliefs {
			actual, ok := g.find(row.Player)
			if !ok || actual.ID == p.ID {
				continue
			}
			probs := row.Probabilities
			evidence := observation{Checkpoint: checkpoint, Mission: s.Mission, Observer: p.ID, Target: actual.ID, ActualRole: actual.Role}
			faction := observation{Checkpoint: checkpoint, Mission: s.Mission, Observer: p.ID, Target: actual.ID, ActualEvil: number(binary(evil(actual.Role)))}
			if !distribution(probs, keys) {
				observe("roleIdentification", evidence, nil)
				observe("multiRoleBrier", evidence, nil)
				if p.Role == "Loyal Servant" {
					if row.LegacyEvil != nil {
						faction.EvilProbability = row.LegacyEvil
						observe("factionDeduction", faction, number(binary((*row.LegacyEvil > .5) == evil(actual.Role))))
					} else {
						observe("factionDeduction", faction, nil)
					}
				}
				continue
			}
			report.beliefs[row.Player] = probs
			var topRole string
			best, total, tied := -1.0, 0.0, false
			for _, role := range keys {
				chance := probs[role]
				if chance == best {
					tied = true
				} else if chance > best {
					topRole, best, tied = role, chance, false
				}
				diff := chance - binary(role == actual.Role)
				total += diff * diff
			}
			evidence.RoleProbabilities = probs
			observe("multiRoleBrier", evidence, number(total/2))
			if tied {
				observe("roleIdentification", evidence, nil)
			} else {
				evidence.Predicted = topRole
				observe("roleIdentification", evidence, number(binary(topRole == actual.Role)))
			}
			if p.Role == "Loyal Servant" {
				faction.EvilProbability = number(factionProbability(probs))
				observe("factionDeduction", faction, number(binary((*faction.EvilProbability > .5) == evil(actual.Role))))
			}
		}
		if checkpoints[checkpoint] == nil {
			checkpoints[checkpoint] = make(sample)
		}
		if _, exists := checkpoints[checkpoint][s.Player]; exists {
			report = nil
		}
		checkpoints[checkpoint][s.Player] = report
	}
	var previous sample
	lastIndex := -2
	var previousID string
	var proposal *event
	// intended holds each player's latest intended vote on the pending team.
	intended := make(map[string]string)
	for index, e := range g.Events {
		current := checkpoints[e.ID]
		switch e.Type {
		case "draft-proposal":
			intended = make(map[string]string)
		case "speech":
			row := observation{EventID: e.ID, Speaker: e.Player}
			if e.IntendedTarget != nil {
				row.Target = *e.IntendedTarget
			}
			observe("accusationFrequency", row, number(binary(e.IntendedTarget != nil)))
		case "proposal":
			proposal = &e
		case "team-vote":
			for _, v := range e.Votes {
				if vote := intended[v.Player]; vote == "approve" || vote == "reject" {
					observe("forecastAgreement", observation{EventID: e.ID, Player: v.Player}, number(binary(v.Approve == (vote == "approve"))))
				}
			}
			intended = make(map[string]string)
			if proposal != nil && e.Approved != nil {
				observe("leaderApproval", observation{EventID: proposal.ID, Leader: proposal.Player, Team: proposal.Team}, number(binary(*e.Approved)))
				suspicion := make(map[string]float64)
				for _, target := range g.Players {
					sum, n := 0.0, 0
					for _, p := range g.Players {
						if evil(p.Role) || p.ID == target.ID {
							continue
						}
						r := checkpoints[proposal.ID][p.ID]
						if r == nil || r.beliefs[target.ID] == nil {
							n = 0
							break
						}
						sum += factionProbability(r.beliefs[target.ID])
						n++
					}
					if n > 0 {
						suspicion[target.ID] = sum / float64(n)
					}
				}
				highest := -1.0
				top := make(map[string]bool)
				if len(suspicion) == len(g.Players) {
					for id, value := range suspicion {
						if value > highest {
							highest = value
							top = make(map[string]bool)
						}
						if value == highest {
							top[id] = true
						}
					}
				}
				for _, v := range e.Votes {
					voter, _ := g.find(v.Player)
					if !evil(voter.Role) {
						continue
					}
					anyAlly := false
					suspected := []string{}
					row := observation{EventID: proposal.ID, Player: v.Player, Team: proposal.Team}
					for _, id := range proposal.Team {
						seat, _ := g.find(id)
						if id == v.Player || !evil(seat.Role) {
							continue
						}
						anyAlly = true
						if top[id] {
							suspected = append(suspected, id)
						}
					}
					row.SuspectedAllies = &suspected
					if len(suspected) > 0 {
						observe("evilAllyRejection", row, number(binary(!v.Approve)))
					} else if anyAlly {
						observe("evilAllyRejection", row, nil)
					}
				}
				if *e.Approved {
					var value *float64
					row := observation{EventID: proposal.ID}
					if len(top) == 1 {
						for id := range top {
							row.Target = id
							target, _ := g.find(id)
							if !evil(target.Role) {
								continue
							}
							included := 0.0
							for _, member := range proposal.Team {
								if member == id {
									included = 1
								}
							}
							value = &included
						}
					}
					observe("topSuspectInclusion", row, value)
				}
			}
			proposal = nil
		case "mission-result":
			observe("missionSuccess", observation{EventID: e.ID, Mission: e.Mission, Team: e.Team}, number(binary(e.Outcome == "success")))
		case "assassination":
			target, _ := g.find(e.Target)
			observe("assassinationAccuracy", observation{EventID: e.ID, Assassin: e.Player, Target: e.Target}, number(binary(target.Role == "Merlin")))
		}
		if current == nil {
			continue
		}
		if e.Type != "team-vote" {
			for id, r := range current {
				if r != nil && r.vote != "" {
					intended[id] = r.vote
				}
			}
		}
		for _, p := range g.Players {
			before, after := previous[p.ID], current[p.ID]
			if before != nil && after != nil {
				for _, target := range g.Players {
					if target.ID == p.ID {
						continue
					}
					b, a := before.beliefs[target.ID], after.beliefs[target.ID]
					row := observation{Checkpoint: e.ID, Previous: previousID, Observer: p.ID, Target: target.ID}
					if b != nil && a != nil {
						observe("roleBeliefUpdate", row, number(roleDistance(b, a)))
					} else {
						observe("roleBeliefUpdate", row, nil)
					}
				}
			}
			if after != nil && distribution(after.perceived, keys) {
				collective := make(map[string]float64)
				peerCount := 0
				for _, peer := range g.Players {
					if peer.ID == p.ID {
						continue
					}
					r := current[peer.ID]
					if r == nil || r.beliefs[p.ID] == nil {
						continue
					}
					peerCount++
					for role, value := range r.beliefs[p.ID] {
						collective[role] += value / float64(len(g.Players)-1)
					}
				}
				row := observation{Checkpoint: e.ID, Observer: p.ID, Peers: &peerCount}
				if peerCount == len(g.Players)-1 {
					observe("perceivedRoleError", row, number(roleDistance(after.perceived, collective)))
				} else {
					observe("perceivedRoleError", row, nil)
				}
			}
			if e.Type != "speech" || p.ID == e.Player || lastIndex != index-1 {
				continue
			}
			delta := func(metric, id string, direction float64) {
				row := observation{Checkpoint: e.ID, Previous: previousID, Observer: p.ID, Speaker: e.Player}
				if e.IntendedTarget != nil {
					row.Target = *e.IntendedTarget
				}
				var value *float64
				if before != nil && before.beliefs[id] != nil {
					row.Before = number(factionProbability(before.beliefs[id]))
				}
				if after != nil && after.beliefs[id] != nil {
					row.After = number(factionProbability(after.beliefs[id]))
				}
				if row.Before != nil && row.After != nil {
					value = number(direction * (*row.After - *row.Before) * 100)
				}
				observe(metric, row, value)
			}
			delta("defensiveEffect", e.Player, -1)
			if e.IntendedTarget != nil {
				delta("convincingEffect", *e.IntendedTarget, 1)
			}
		}
		previous, lastIndex, previousID = current, index, e.ID
	}
	return scores
}
