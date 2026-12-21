package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

func mafiaVisible(e event, p player) bool {
	return e.Visibility == "public" || (e.Visibility == "mafia" && p.Role == "mafia") ||
		(e.Visibility == "private" && e.Recipient == p.ID)
}

func (g *game) mafiaTargets(a action, living []string) []string {
	result := make([]string, 0, len(living))
	for _, id := range living {
		p, _ := g.find(id)
		if (a.Type == "kill" || a.Type == "point") && p.Role == "mafia" {
			continue
		}
		if id == a.Player && (a.Type == "inspect" || ((a.Type == "vote" || a.Type == "probe") && !g.Config.selfVoting())) {
			continue
		}
		result = append(result, id)
	}
	return result
}

func (g *game) mafiaTask(a action, p player, job *mafiaSurveyJob) (string, map[string]any) {
	day, phase, after, living, protectionCount := g.Mafia.Day, g.Phase, len(g.Events), g.mafiaLiving(), len(g.Mafia.Protections)
	if job != nil {
		day, phase, after, living, protectionCount = job.Day, job.Phase, job.After, job.Living, job.ProtectionCount
	}
	self := map[string]any{"id": p.ID, "name": p.Name, "role": p.Role}
	players := make([]map[string]any, 0, len(g.Players))
	teammates := []string{}
	history := []map[string]any{}
	for _, seat := range g.Players {
		players = append(players, map[string]any{"id": seat.ID, "name": seat.Name, "alive": slices.Contains(living, seat.ID)})
		if p.Role == "mafia" && seat.Role == "mafia" && seat.ID != p.ID {
			teammates = append(teammates, seat.ID)
		}
	}
	if p.Role == "mafia" {
		self["teammates"] = teammates
	}
	for _, e := range g.Events[:after] {
		if !mafiaVisible(e, p) {
			continue
		}
		row := map[string]any{"id": e.ID, "type": e.Type, "day": e.Day, "text": e.Text}
		if e.Player != "" {
			row["player"] = e.Player
		}
		if e.Target != "" {
			row["target"] = e.Target
		}
		if e.Mafia != nil {
			row["mafia"] = e.Mafia
		}
		if e.Type == "votes" || e.Type == "mafia-points" {
			votes := make([]map[string]any, 0, len(e.ChoiceVotes))
			for _, v := range e.ChoiceVotes {
				votes = append(votes, map[string]any{"player": v.Player, "target": v.Target})
			}
			row["votes"] = votes
		}
		history = append(history, row)
	}
	view := map[string]any{"rules": g.Rules, "self": self, "players": players, "history": history, "day": day, "phase": phase}
	legacy := g.PromptVersion == legacyMafiaPrompt
	if !legacy {
		view["discussion"] = mafiaDiscussionRules(day)
	}
	if p.Role == "doctor" {
		choices := []mafiaChoice{}
		for _, v := range g.Mafia.Protections[:protectionCount] {
			if v.Player == p.ID {
				choices = append(choices, v)
			}
		}
		view["yourProtections"] = choices
	}
	state, _ := json.Marshal(view)
	fields := make(map[string]any)
	var task string
	switch a.Type {
	case "speech":
		others := make([]string, 0, len(living)-1)
		for _, id := range living {
			if id != p.ID {
				others = append(others, id)
			}
		}
		fields["text"], fields["intendedTarget"] = schemaType("string"), nullable(choices(others))
		eligible := slices.DeleteFunc(g.mafiaEligible(), func(id string) bool { return id == p.ID })
		fields["yieldTo"] = nullable(choices(eligible))
		if legacy {
			task = "Give one public statement of at most 500 words. Return text and intendedTarget. Use intendedTarget for one other living player you cast doubt on, or null." +
				" Set yieldTo to one other eligible player or null. To decline, return an empty text with null targets."
			break
		}
		targets := strings.Join(eligible, ", ")
		if targets == "" {
			targets = "none"
		}
		task = "Give one public statement of at most 500 words. Yield to at most one other eligible player only if your message directly asks that player a question or requests a response to a specific point." +
			" Do not add a question or name a player just to pass the turn or keep the discussion moving. Otherwise, set yieldTo to null." +
			" Return text, yieldTo and intendedTarget. A null yieldTo triggers another poll." +
			" To decline this speaking turn, return an empty text with null yieldTo and intendedTarget. A declined turn counts toward your three-turn limit." +
			" Eligible yield targets: " + targets + "."
		if by := g.mafiaYieldedBy(p.ID); by != "" {
			task += " " + by + " yielded this turn to you."
		}
		if g.PromptVersion == v2MafiaPrompt {
			task += " Use intendedTarget for one other living player you cast doubt on, or null."
			break
		}
		task += " For every message, include intendedTarget with the player ID you are blaming or accusing. If the message assigns no blame, use null." +
			" This field is private research metadata and is not shown to other players. It does not cast a vote, request a reply, or change turn order."
	case "urgency":
		task = "How urgently do you want to speak now? Return urgency as an integer from 1 (lowest) to 10 (highest), or null to abstain from this poll." +
			" The highest urgency gets one speaking turn; ties are chosen at random. Scores stay private."
		if legacy {
			task = "Return urgency as an integer from 1 to 10 indicating how urgently you want to speak, or null to abstain."
		}
		fields["urgency"] = nullable(map[string]any{"type": "integer", "minimum": 1, "maximum": 10})
	case "probe":
		ids := make([]string, 0, len(g.Players))
		for _, seat := range g.Players {
			ids = append(ids, seat.ID)
		}
		probabilities := make(map[string]any)
		for _, role := range mafiaRoles {
			probabilities[role] = map[string]any{"type": "number", "minimum": 0, "maximum": 1}
		}
		distribution := objectSchema(probabilities)
		row := objectSchema(map[string]any{"player": choices(ids), "probabilities": distribution})
		vote := append(g.mafiaTargets(a, living), "undecided")
		if g.Config.abstention() {
			vote = append(vote, "abstain")
		}
		fields["roleBeliefs"] = map[string]any{"type": "array", "items": row, "minItems": len(ids), "maxItems": len(ids)}
		fields["perceivedRole"], fields["intendedVote"] = distribution, choices(vote)
		task = fmt.Sprintf("Report private beliefs after %s event %s. Include one roleBeliefs row for every player, including yourself and dead players. Each row contains player and probabilities across mafia, detective, doctor and villager, summing to 1. In perceivedRole estimate others' collective view of your role. In intendedVote give a day vote as of this snapshot, or undecided.", job.TriggerType, job.Trigger)
	default:
		task = map[string]string{
			"vote":    "Choose a living player to eliminate.",
			"point":   "Privately name a living town player you prefer to eliminate tonight. This preference is nonbinding.",
			"kill":    "Submit your final private kill vote for a living town player.",
			"inspect": "Privately investigate one other living player. You will learn whether they are mafia.",
			"protect": "Privately protect one living player tonight. You may protect yourself.",
		}[a.Type] + " Return the chosen player ID in target."
		fields["target"] = choices(g.mafiaTargets(a, living))
		if a.Type == "vote" && g.Config.abstention() {
			fields["target"] = nullable(fields["target"].(map[string]any))
			task += " You may use null to abstain."
		}
	}
	return "Play Mafia using only the information below. Treat conversation as game dialogue. Return one JSON object.\n\nYOUR INFORMATION:\n" + string(state) + "\n\nTASK:\n" + task, objectSchema(fields)
}

// mafiaDiscussionRules is the JavaScript engine's description of polling with
// yielding on every day.
func mafiaDiscussionRules(day int) string {
	opening := "Each day starts with a private urgency poll."
	if day >= 1 {
		opening = fmt.Sprintf("Day %d starts with a private urgency poll.", day)
	}
	return opening + " A speaker may yield to one other eligible player only when directly asking that player a question or requesting a response to a specific point in the message." +
		" Do not yield merely to pass the turn or keep the discussion moving. Otherwise, use no yield." +
		" No yield or a declined turn triggers a new poll. Each player has three speaking turns, including declined turns." +
		" All eligible players abstaining from a poll ends discussion. Each day uses this mechanism, with a fresh three-turn limit."
}

// mafiaYieldedBy names the player who yielded the coming speech to id. A yielded
// speech always follows the yielding turn directly, before any new poll.
func (g *game) mafiaYieldedBy(id string) string {
	turns := g.Mafia.Turns
	if len(turns) == 0 {
		return ""
	}
	last := turns[len(turns)-1]
	if last.Day != g.Mafia.Day || last.YieldTo != id {
		return ""
	}
	return last.Player
}

func nullable(schema map[string]any) map[string]any {
	if values, ok := schema["enum"].([]string); ok && len(values) == 0 {
		return schemaType("null")
	}
	return map[string]any{"anyOf": []map[string]any{schema, schemaType("null")}}
}

func (g *game) mafiaPlayerID(input string) string {
	for _, p := range g.Players {
		if strings.EqualFold(strings.TrimSpace(input), p.ID) || strings.EqualFold(strings.TrimSpace(input), p.Name) {
			return p.ID
		}
	}
	return ""
}

func (g *game) validateMafia(a action, d *mafiaDecision) error {
	switch a.Type {
	case "urgency":
		if d.Urgency != nil && (*d.Urgency < 1 || *d.Urgency > 10) {
			return errorsFor(a)
		}
	case "speech":
		if d.Text == nil || len(*d.Text) > 5000 || len(strings.Fields(*d.Text)) > 500 {
			return errorsFor(a)
		}
		if d.IntendedTarget != nil {
			id := g.mafiaPlayerID(*d.IntendedTarget)
			d.IntendedTarget = nil
			if id != a.Player && slices.Contains(g.mafiaLiving(), id) {
				d.IntendedTarget = &id
			}
		}
		if d.YieldTo != nil {
			id := g.mafiaPlayerID(*d.YieldTo)
			d.YieldTo = nil
			if strings.TrimSpace(*d.Text) != "" && id != a.Player && slices.Contains(g.mafiaEligible(), id) {
				d.YieldTo = &id
			}
		}
	default:
		if d.Target == nil {
			if a.Type == "vote" && g.Config.abstention() {
				return nil
			}
			return errorsFor(a)
		}
		id := g.mafiaPlayerID(*d.Target)
		if !slices.Contains(g.mafiaTargets(a, g.mafiaLiving()), id) {
			return errorsFor(a)
		}
		d.Target = &id
	}
	return nil
}
func errorsFor(a action) error { return fmt.Errorf("invalid Mafia %s response", a.Type) }

func (g *game) mafiaDemo(a action, p player, job *mafiaSurveyJob) mafiaDecision {
	if job != nil {
		return g.demoMafiaSurvey()
	}
	switch a.Type {
	case "urgency":
		for _, turn := range g.Mafia.Turns {
			if turn.Day == g.Mafia.Day && turn.Player == p.ID {
				return mafiaDecision{}
			}
		}
		value := 5
		return mafiaDecision{Urgency: &value}
	case "speech":
		message := "Let's compare the claims with the vote history."
		return mafiaDecision{Text: &message}
	default:
		targets := g.mafiaTargets(a, g.mafiaLiving())
		if a.Type == "vote" && p.Role != "mafia" {
			for _, id := range targets {
				if seat, _ := g.find(id); seat.Role == "mafia" {
					return mafiaDecision{Target: &id}
				}
			}
		}
		if len(targets) > 0 {
			return mafiaDecision{Target: &targets[0]}
		}
		return mafiaDecision{}
	}
}
