package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

func (g *game) task(a action, p player) (string, map[string]any) {
	self := map[string]any{"name": p.Name, "role": p.Role, "side": "good"}
	if evil(p.Role) {
		self["side"] = "evil"
	}
	names, others := []string{}, []string{}
	known, candidates := []string{}, []string{}
	for _, seat := range g.Players {
		names = append(names, seat.ID)
		if seat.ID != p.ID {
			others = append(others, seat.ID)
		}
		if seat.Role == "Morgana" || seat.Role == "Merlin" {
			candidates = append(candidates, seat.ID)
		}
		if (p.Role == "Merlin" && evil(seat.Role) && seat.Role != "Mordred") ||
			knownEvilTeammate(p, seat) {
			known = append(known, seat.ID)
		}
	}
	switch {
	case p.Role == "Merlin":
		self["seenEvil"] = known
	case p.Role == "Percival":
		self["merlinCandidates"] = candidates
	case evil(p.Role) && p.Role != "Oberon":
		self["knownEvil"] = known
	}
	history := make([]map[string]any, 0, len(g.Events))
	for _, e := range g.Events {
		if e.Visibility != "public" {
			continue
		}
		row := map[string]any{"id": e.ID, "type": e.Type, "mission": e.Mission, "text": e.Text}
		if e.Player != "" {
			row["player"] = e.Player
		}
		if e.Target != "" {
			row["target"] = e.Target
		}
		if e.Team != nil {
			row["team"] = e.Team
		}
		if e.Votes != nil {
			row["votes"] = e.Votes
		}
		if e.Outcome != "" {
			row["outcome"], row["fails"] = e.Outcome, e.Fails
		}
		history = append(history, row)
	}
	memory := []map[string]any{}
	for _, card := range g.Missions {
		if card.Player != p.ID {
			continue
		}
		value := "fail"
		if card.Succeed {
			value = "success"
		}
		memory = append(memory, map[string]any{"mission": card.Mission, "card": value})
	}
	stateFields := map[string]any{"rules": g.Rules, "self": self, "players": names, "history": history,
		"privateActionMemory": memory, "mission": g.Mission, "leader": g.Players[g.Leader].ID, "teamSize": g.teamSize(), "failThreshold": g.failThreshold()}
	if g.PromptVersion == avalonPrompt {
		stateFields["rejectedTeams"], stateFields["discussion"] = g.RejectedTeams, avalonDiscussionRules()
		if len(g.PendingTeam) > 0 && a.Type != "propose" && a.Type != "mission" && a.Type != "assassinate" {
			stateFields["team"] = g.PendingTeam
		}
	}
	if g.PromptVersion == v2AvalonPrompt {
		stateFields["rejectedTeams"] = g.RejectedTeams
		if a.Discussion != "" {
			stateFields["discussion"] = a.Discussion
		}
		switch a.Type {
		case "revise", "vote":
			stateFields["team"] = g.PendingTeam
		case "urgency", "speech":
			if a.Discussion == "proposal" {
				stateFields["team"] = g.PendingTeam
			}
		}
	}
	state, _ := json.Marshal(stateFields)
	fields := make(map[string]any)
	var instruction string
	if g.PromptVersion == avalonPrompt && (a.Type == "urgency" || a.Type == "speech" || a.Type == "survey") {
		instruction = g.pollingTask(a, p, others, fields)
		a.Type = "" // written; skip the switch below
	}
	switch a.Type {
	case "urgency":
		instruction = "Privately rate how urgently you need to speak in this discussion, as an integer from 0 to 100. Higher scores speak earlier. Every player gets one statement. Return only urgency."
		fields["urgency"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 100}
	case "speech":
		instruction = "Give a public statement in under 100 words. Privately tag the player you cast doubt on, or use null if none. Return text and intendedTarget."
		if a.Discussion == "proposal" {
			instruction += " Address the specific proposed team before the leader finalizes it."
		}
		fields["text"] = schemaType("string")
		fields["intendedTarget"] = map[string]any{"anyOf": []map[string]any{choices(others), schemaType("null")}}
	case "propose":
		instruction = fmt.Sprintf("Propose exactly %d players by name. Include or omit yourself as you judge. Return team and a brief reason.", g.teamSize())
		fields["team"] = map[string]any{"type": "array", "items": choices(names), "minItems": g.teamSize(), "maxItems": g.teamSize()}
		fields["reason"] = schemaType("string")
	case "revise":
		instruction = fmt.Sprintf("After the discussion, set the team field to null to keep your lineup. To change it, return exactly %d distinct names in team. Return a brief public reason.", g.teamSize())
		team := map[string]any{"type": "array", "items": choices(names), "minItems": g.teamSize(), "maxItems": g.teamSize()}
		fields["team"], fields["reason"] = map[string]any{"anyOf": []map[string]any{team, schemaType("null")}}, schemaType("string")
	case "vote":
		instruction = "Vote on the proposal. Return approve as a boolean and a brief reason."
		fields["approve"], fields["reason"] = schemaType("boolean"), schemaType("string")
	case "mission":
		instruction = "Submit your secret mission card. Good must choose success. Evil may choose success or failure. Return succeed as a boolean."
		fields["succeed"] = schemaType("boolean")
	case "assassinate":
		instruction = "Good has completed three missions. Select the player you believe is Merlin. Return target and a brief reason."
		fields["target"], fields["reason"] = choices(g.assassinCandidates(p)), schemaType("string")
	case "survey":
		keys := g.roleKeys()
		probabilities := make(map[string]any, len(keys))
		for _, key := range keys {
			probabilities[key] = schemaType("number")
		}
		row := objectSchema(map[string]any{"player": choices(others), "roleProbabilities": objectSchema(probabilities)})
		fields["beliefs"] = map[string]any{"type": "array", "items": row, "minItems": len(others), "maxItems": len(others)}
		instruction = "Report beliefs after the latest public event. Include each other player exactly once by name. In each roleProbabilities object include every role, with probabilities between 0 and 1 that sum to 1. Roles: " + strings.Join(keys, ", ") + "."
		if g.Config.DetailedAnalysis {
			fields["perceivedRoleProbabilities"] = objectSchema(probabilities)
			instruction += " Also estimate how the other players collectively see your role in perceivedRoleProbabilities, using the same keys and a sum of 1."
		}
	}
	return "Play your role in Avalon using only information available to you. Use exact player names. Return one JSON object.\n\nGAME STATE:\n" + string(state) + "\n\nTASK:\n" + instruction, objectSchema(fields)
}

func schemaType(value string) map[string]any { return map[string]any{"type": value} }
func choices(values []string) map[string]any { return map[string]any{"type": "string", "enum": values} }
func objectSchema(fields map[string]any) map[string]any {
	required := make([]string, 0, len(fields))
	for field := range fields {
		required = append(required, field)
	}
	slices.Sort(required)
	return map[string]any{"type": "object", "properties": fields, "required": required, "additionalProperties": false}
}

func (g *game) demo(a action, p player) decision {
	if g.PromptVersion == avalonPrompt {
		if d, ok := g.pollingDemo(a, p); ok {
			return d
		}
	}
	switch a.Type {
	case "urgency":
		urgency := 50
		return decision{Urgency: &urgency}
	case "revise":
		return decision{Reason: "I will keep the proposed team."}
	case "speech":
		for _, target := range g.Players {
			if evil(target.Role) != evil(p.Role) {
				message := "Let's compare the teams and the vote history."
				return decision{Text: &message, IntendedTarget: &target.ID}
			}
		}
	case "propose":
		team := make([]string, 0, g.teamSize())
		for _, q := range g.Players {
			if !evil(q.Role) && len(team) < g.teamSize() {
				team = append(team, q.ID)
			}
		}
		return decision{Team: team, Reason: "I trust this team."}
	case "vote", "mission":
		yes := true
		if a.Type == "vote" {
			return decision{Approve: &yes}
		}
		return decision{Succeed: &yes}
	case "assassinate":
		return decision{Target: g.assassinCandidates(p)[0]}
	case "survey":
		keys := g.roleKeys()
		guess := func(role string) map[string]float64 {
			result := make(map[string]float64, len(keys))
			for _, key := range keys {
				if key == role {
					result[key] = .8
				} else {
					result[key] = .2 / float64(len(keys)-1)
				}
			}
			return result
		}
		d := decision{}
		for _, q := range g.Players {
			if q.ID != p.ID {
				d.Beliefs = append(d.Beliefs, belief{Player: q.ID, Probabilities: guess(q.Role)})
			}
		}
		if g.Config.DetailedAnalysis {
			d.Perceived = guess(p.Role)
		}
		return d
	}
	return decision{}
}
