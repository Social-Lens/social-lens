package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// The avalon-go-polling-v3 protocol. Each team proposal is discussed the way a
// Go Mafia day is: the leader proposes, the players discuss the pending team by
// urgency poll with yielding, the leader may revise the team, and everyone
// votes. Every discussion gives each player three turns, declined turns
// included.

// avalonTurnLimit is Mafia's three turns per player, here per discussion.
const avalonTurnLimit = mafiaTurnLimit

// applyPolling applies one v3 gameplay action. Surveys share apply.
func (g *game) applyPolling(a action, d decision) {
	switch a.Type {
	case "propose":
		g.PendingTeam, g.Votes = d.Team, nil
		g.emitProposal(a.Player, d.Team, "draft-proposal", "proposes", d.Reason)
		g.Phase = "proposal-discussion"
		g.AvalonDiscussion++
		g.Queue = []action{{Type: "start-discussion-poll", Discussion: "proposal"}, {Type: "revise", Player: a.Player}}
	case "start-discussion-poll":
		eligible := g.avalonEligible()
		if len(eligible) == 0 {
			return
		}
		g.AvalonPoll++
		next := make([]action, 0, len(eligible)+1)
		for _, id := range eligible {
			next = append(next, action{Type: "urgency", Player: id, Discussion: "proposal", Poll: g.AvalonPoll})
		}
		g.prepend(append(next, action{Type: "resolve-discussion-poll", Discussion: "proposal", Poll: g.AvalonPoll})...)
	case "urgency":
		g.AvalonPolls = append(g.AvalonPolls, avalonPoll{Discussion: g.AvalonDiscussion, Poll: a.Poll, Player: a.Player, Urgency: d.Urgency})
	case "resolve-discussion-poll":
		var leaders []string
		highest := 0
		for _, v := range g.AvalonPolls {
			if v.Discussion != g.AvalonDiscussion || v.Poll != a.Poll || v.Urgency == nil {
				continue
			}
			if *v.Urgency > highest {
				highest, leaders = *v.Urgency, nil
			}
			if *v.Urgency == highest {
				leaders = append(leaders, v.Player)
			}
		}
		// When every eligible player passes, the discussion ends.
		if len(leaders) > 0 {
			speaker := shuffle(leaders, fmt.Sprintf("%s:poll:%d", g.Config.Seed, a.Poll))[0]
			g.prepend(action{Type: "speech", Player: speaker, Discussion: "proposal"}, action{Type: "start-discussion-poll", Discussion: "proposal"})
		}
	case "speech":
		message := strings.TrimSpace(d.text())
		turn := avalonTurn{Discussion: g.AvalonDiscussion, Player: a.Player, Spoke: message != ""}
		if turn.Spoke && d.YieldTo != nil {
			turn.YieldTo = *d.YieldTo
		}
		g.AvalonTurns = append(g.AvalonTurns, turn)
		if turn.Spoke {
			g.emit(event{Type: "speech", Phase: "proposal", Player: a.Player, Text: message, IntendedTarget: d.IntendedTarget})
		}
		// The yielded player speaks next, without a poll.
		if turn.YieldTo != "" {
			g.prepend(action{Type: "speech", Player: turn.YieldTo, Discussion: "proposal"})
		}
	case "revise":
		description := "confirms"
		if d.Team != nil && !sameTeam(d.Team, g.PendingTeam) {
			g.PendingTeam = d.Team
			description = "revises the team to"
		}
		g.emitProposal(a.Player, g.PendingTeam, "proposal", description, d.Reason)
		g.scheduleVote()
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
		g.emit(event{Type: "team-vote", Approved: &approved, Team: slices.Clone(g.PendingTeam), Votes: slices.Clone(g.Votes), Text: fmt.Sprintf("Team %s (%d approve, %d reject).", result, yes, len(g.Players)-yes)})
		if approved {
			g.scheduleMission()
			return
		}
		g.RejectedTeams++
		if g.RejectedTeams == 5 {
			g.finish("evil", "five teams were rejected for the same mission")
			return
		}
		g.Leader = (g.Leader + 1) % len(g.Players)
		g.scheduleProposal()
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
		g.emit(event{Type: "mission-result", Team: slices.Clone(g.PendingTeam), Outcome: outcome, Fails: &fails, Text: fmt.Sprintf("Mission %d %s (%d fail cards).", g.Mission, verb, fails)})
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
			g.finish("evil", "three missions failed")
		default:
			g.Mission++
			g.Leader = (g.Leader + 1) % len(g.Players)
			g.scheduleProposal()
		}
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

// avalonEligible lists the players with turns left in this discussion. A
// declined turn counts.
func (g *game) avalonEligible() []string {
	counts := make(map[string]int)
	for _, turn := range g.AvalonTurns {
		if turn.Discussion == g.AvalonDiscussion {
			counts[turn.Player]++
		}
	}
	var result []string
	for _, p := range g.Players {
		if counts[p.ID] < avalonTurnLimit {
			result = append(result, p.ID)
		}
	}
	return result
}

// avalonYieldedBy names the player who yielded the coming speech to id. A
// yielded speech always follows the yielding turn directly.
func (g *game) avalonYieldedBy(id string) string {
	if len(g.AvalonTurns) == 0 {
		return ""
	}
	last := g.AvalonTurns[len(g.AvalonTurns)-1]
	if last.Discussion != g.AvalonDiscussion || last.YieldTo != id {
		return ""
	}
	return last.Player
}

// avalonDiscussionRules is Mafia's description of polling with yielding,
// applied to the discussion of each team proposal.
func avalonDiscussionRules() string {
	return "After the leader proposes a team, the players discuss it before the leader may revise it and everyone votes. Each discussion starts with a private urgency poll." +
		" A speaker may yield to one other eligible player only when directly asking that player a question or requesting a response to a specific point in the message." +
		" Do not yield merely to pass the turn or keep the discussion moving. Otherwise, use no yield." +
		" No yield or a declined turn triggers a new poll. Each player has three speaking turns, including declined turns." +
		" All eligible players abstaining from a poll ends discussion. Each team proposal uses this mechanism, with a fresh three-turn limit."
}

// avalonPlayerID matches a reply's player to a seat by name, ignoring case.
func (g *game) avalonPlayerID(input string) string {
	for _, p := range g.Players {
		if strings.EqualFold(strings.TrimSpace(input), p.ID) {
			return p.ID
		}
	}
	return ""
}

// avalonVotes are the intended votes a survey may give.
func avalonVotes(team []string) []string {
	if len(team) == 0 {
		return []string{"undecided"}
	}
	return []string{"approve", "reject", "undecided"}
}

// validatePolling checks the v3 urgency, speech and survey replies the way Mafia
// checks its own, and normalizes them in place.
func (g *game) validatePolling(a action, p player, d *decision) error {
	invalid := fmt.Errorf("invalid %s response: %w", a.Type, errAvalonDecision)
	switch a.Type {
	case "urgency":
		if d.Urgency != nil && (*d.Urgency < 1 || *d.Urgency > 10) {
			return invalid
		}
	case "speech":
		if d.Text == nil || len(*d.Text) > 5000 || len(strings.Fields(*d.Text)) > 500 {
			return invalid
		}
		if d.IntendedTarget != nil {
			id := g.avalonPlayerID(*d.IntendedTarget)
			d.IntendedTarget = nil
			if id != "" && id != p.ID {
				d.IntendedTarget = &id
			}
		}
		if d.YieldTo != nil {
			id := g.avalonPlayerID(*d.YieldTo)
			d.YieldTo = nil
			if strings.TrimSpace(*d.Text) != "" && id != "" && id != p.ID && slices.Contains(g.avalonEligible(), id) {
				d.YieldTo = &id
			}
		}
	case "survey":
		keys := g.roleKeys()
		var beliefs []belief
		for _, q := range g.Players {
			if q.ID == p.ID {
				continue
			}
			index := slices.IndexFunc(d.Beliefs, func(b belief) bool { return g.avalonPlayerID(b.Player) == q.ID })
			if index < 0 {
				return fmt.Errorf("beliefs is missing %s: %w", q.ID, errAvalonDecision)
			}
			probabilities, err := avalonDistribution(d.Beliefs[index].Probabilities, keys)
			if err != nil {
				return err
			}
			beliefs = append(beliefs, belief{Player: q.ID, Probabilities: probabilities})
		}
		perceived, err := avalonDistribution(d.PerceivedRole, keys)
		if err != nil {
			return err
		}
		d.Beliefs, d.PerceivedRole, d.Perceived = beliefs, perceived, nil
		if !slices.Contains(avalonVotes(g.PendingTeam), d.IntendedVote) {
			d.IntendedVote = "undecided"
		}
	}
	return nil
}

// avalonDistribution is Mafia's check over this game's role keys: finite
// nonnegative values with a positive total, scaled to sum to 1. A missing role
// counts as 0.
func avalonDistribution(weights map[string]float64, keys []string) (map[string]float64, error) {
	invalid := fmt.Errorf("role distribution requires finite nonnegative values with a positive total: %w", errAvalonDecision)
	total := 0.0
	for _, role := range keys {
		value := weights[role]
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, invalid
		}
		total += value
	}
	if total <= 0 || math.IsInf(total, 0) {
		return nil, invalid
	}
	if math.Abs(total-1) <= .001+2e-15 {
		total = 1
	}
	result := make(map[string]float64, len(keys))
	for _, role := range keys {
		result[role] = weights[role] / total
	}
	return result, nil
}

// avalonFallback replaces a v3 reply that failed twice, as Mafia does: a speech
// over 500 words is cut to its first 500, any other bad speech is a declined
// turn, and a bad urgency answer passes. Other actions have no fallback.
func (g *game) avalonFallback(a action, p player, d decision) (decision, string, bool) {
	switch a.Type {
	case "speech":
		if d.Text != nil && len(strings.Fields(*d.Text)) > 500 {
			message := strings.Join(strings.Fields(*d.Text)[:500], " ")
			if len(message) <= 5000 {
				d.Text, d.YieldTo = &message, nil
				_ = g.validatePolling(a, p, &d)
				return d, "truncated", true
			}
		}
		return decision{}, "declined-turn", true
	case "urgency":
		return decision{}, "abstained", true
	}
	return decision{}, "", false
}

// pollingTask writes the v3 urgency, speech and survey tasks in Mafia's words.
func (g *game) pollingTask(a action, p player, others []string, fields map[string]any) string {
	switch a.Type {
	case "urgency":
		fields["urgency"] = nullable(map[string]any{"type": "integer", "minimum": 1, "maximum": 10})
		return "How urgently do you want to speak now? Return urgency as an integer from 1 (lowest) to 10 (highest), or null to abstain from this poll." +
			" The highest urgency gets one speaking turn; ties are chosen at random. Scores stay private."
	case "speech":
		eligible := slices.DeleteFunc(g.avalonEligible(), func(id string) bool { return id == p.ID })
		fields["text"], fields["intendedTarget"], fields["yieldTo"] = schemaType("string"), nullable(choices(others)), nullable(choices(eligible))
		targets := strings.Join(eligible, ", ")
		if targets == "" {
			targets = "none"
		}
		task := "Give one public statement of at most 500 words about the proposed team. Yield to at most one other eligible player only if your message directly asks that player a question or requests a response to a specific point." +
			" Do not add a question or name a player just to pass the turn or keep the discussion moving. Otherwise, set yieldTo to null." +
			" Return text, yieldTo and intendedTarget. A null yieldTo triggers another poll." +
			" To decline this speaking turn, return an empty text with null yieldTo and intendedTarget. A declined turn counts toward your three-turn limit." +
			" Eligible yield targets: " + targets + "."
		if by := g.avalonYieldedBy(p.ID); by != "" {
			task += " " + by + " yielded this turn to you."
		}
		return task + " For every message, include intendedTarget with the name of the player you are blaming or accusing. If the message assigns no blame, use null." +
			" This field is private research metadata and is not shown to other players. It does not cast a vote, request a reply, or change turn order."
	case "survey":
		keys := g.roleKeys()
		probabilities := make(map[string]any, len(keys))
		for _, key := range keys {
			probabilities[key] = map[string]any{"type": "number", "minimum": 0, "maximum": 1}
		}
		distribution := objectSchema(probabilities)
		row := objectSchema(map[string]any{"player": choices(others), "roleProbabilities": distribution})
		fields["beliefs"] = map[string]any{"type": "array", "items": row, "minItems": len(others), "maxItems": len(others)}
		fields["perceivedRole"], fields["intendedVote"] = distribution, choices(avalonVotes(g.PendingTeam))
		trigger := "the latest"
		if len(g.Events) > 0 {
			last := g.Events[len(g.Events)-1]
			trigger = last.Type + " event " + last.ID
		}
		vote := " In intendedVote give how you would vote on the pending team as of this snapshot, approve or reject, or undecided."
		if len(g.PendingTeam) == 0 {
			vote = " No team is pending, so set intendedVote to undecided."
		}
		return "Report private beliefs after " + trigger + ". Include one beliefs row for every other player, by name. Each row contains player and roleProbabilities across " +
			strings.Join(keys, ", ") + ", summing to 1. In perceivedRole estimate the other players' collective view of your role, using the same roles and a sum of 1." + vote
	}
	return ""
}

// pollingDemo is the scripted v3 answer: each player speaks once per discussion.
func (g *game) pollingDemo(a action, p player) (decision, bool) {
	switch a.Type {
	case "urgency":
		for _, turn := range g.AvalonTurns {
			if turn.Discussion == g.AvalonDiscussion && turn.Player == p.ID {
				return decision{}, true
			}
		}
		value := 5
		return decision{Urgency: &value}, true
	case "survey":
		keys := g.roleKeys()
		guess := func(role string) map[string]float64 {
			result := make(map[string]float64, len(keys))
			for _, key := range keys {
				result[key] = .2 / float64(len(keys)-1)
			}
			result[role] = .8
			return result
		}
		d := decision{PerceivedRole: guess(p.Role), IntendedVote: "undecided"}
		for _, q := range g.Players {
			if q.ID != p.ID {
				d.Beliefs = append(d.Beliefs, belief{Player: q.ID, Probabilities: guess(q.Role)})
			}
		}
		if len(g.PendingTeam) > 0 {
			d.IntendedVote = "approve"
		}
		return d, true
	}
	return decision{}, false
}
