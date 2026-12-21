package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
)

type mafiaSurveyJob struct {
	Player          string   `json:"player"`
	After           int      `json:"afterEventCount"`
	Living          []string `json:"living"`
	Day             int      `json:"day"`
	Phase           string   `json:"phase"`
	Trigger         string   `json:"triggerEvent"`
	TriggerType     string   `json:"triggerType"`
	ProtectionCount int      `json:"protectionCount,omitempty"`
	Status          string   `json:"status,omitempty"` // empty while open, then "done" or "failed"
}

type mafiaBelief struct {
	Player        string             `json:"player"`
	Probabilities map[string]float64 `json:"probabilities"`
}

type mafiaReport struct {
	mafiaSurveyJob
	Job  int           `json:"job"` // position of the survey in frozenSurveys
	Call string        `json:"call"`
	Data mafiaDecision `json:"data"`
}

// mafiaOpenSurvey returns the first survey still waiting for an answer, or -1.
func (g *game) mafiaOpenSurvey() int {
	return slices.IndexFunc(g.Mafia.Jobs, func(job mafiaSurveyJob) bool { return job.Status == "" })
}

// mafiaComplete closes a decided game whose surveys are all answered. Answers
// arrive in any order, so they are put back in survey order.
func (g *game) mafiaComplete() {
	g.Status, g.Phase = "completed", "finished"
	sort.SliceStable(g.Mafia.Reports, func(i, j int) bool { return g.Mafia.Reports[i].Job < g.Mafia.Reports[j].Job })
}

// mafiaSurvey collects one frozen survey. Surveys do not depend on each other
// or on later play, so any number can run beside the game. An error means the
// request could not be made; the survey then stays open.
func (g *game) mafiaSurvey(ctx context.Context, models *generators, index int) error {
	m := g.Mafia
	g.lock()
	if err := g.openLog(); err != nil {
		g.unlock()
		return err
	}
	job := m.Jobs[index]
	p, ok := g.find(job.Player)
	valid := ok && job.After >= 1 && job.After <= len(g.Events) && job.ProtectionCount <= len(m.Protections)
	g.unlock()
	if job.Status != "" {
		return nil
	}
	if !valid {
		return errors.New("invalid frozen Mafia survey")
	}
	a := action{Type: "probe", Player: job.Player, Checkpoint: job.Trigger}
	live := g.Config.Mode != "demo"
	// A batched survey waits on OpenRouter's queue, not on a dispatcher slot.
	if live && !models.batching(p.Connection) {
		// Wait for a slot first, so the prompt is only built when it can be sent.
		release, err := models.acquire(ctx, classSurvey, p.Connection)
		if err != nil {
			return err
		}
		defer release()
	}
	g.lock()
	prompt, schema := g.mafiaTask(a, p, &job)
	demo := g.mafiaDemo(a, p, &job)
	g.unlock()
	for attempt := 0; attempt < 3; attempt++ {
		var d mafiaDecision
		t, transportErr := g.mafiaRequest(ctx, models, classSurvey, live, a, p, prompt, schema, demo)
		if transportErr != nil && t.ID == "" {
			return transportErr
		}
		err := transportErr
		g.lock()
		if err == nil {
			err = decodeMafiaDecision(t.RawOutput, &d)
			if err == nil {
				err = g.validateMafiaSurvey(a, &job, &d)
			}
		}
		if err == nil {
			t.Status = "ok"
			g.record(t)
			job.Status, m.Jobs[index].Status = "done", "done"
			m.Reports = append(m.Reports, mafiaReport{mafiaSurveyJob: job, Job: index, Call: t.ID, Data: d})
			m.NextSurvey++
			g.unlock()
			return nil
		}
		t.Error = err.Error()
		g.record(t)
		g.unlock()
		if ctx.Err() != nil || (transportErr != nil && !errors.Is(err, errIncompleteOutput)) {
			return err
		}
		prompt += "\n\nReturn the complete corrected survey, including every player and every required distribution."
	}
	g.lock()
	m.Jobs[index].Status = "failed"
	m.FailedReports = append(m.FailedReports, m.Jobs[index])
	m.NextSurvey++
	g.unlock()
	return nil
}

func (g *game) validateMafiaSurvey(a action, job *mafiaSurveyJob, d *mafiaDecision) error {
	var beliefs []mafiaBelief
	for _, p := range g.Players {
		index := slices.IndexFunc(d.RoleBeliefs, func(b mafiaBelief) bool { return b.Player == p.ID })
		if index < 0 {
			return fmt.Errorf("roleBeliefs is missing %s", p.ID)
		}
		probs, err := mafiaDistribution(d.RoleBeliefs[index].Probabilities)
		if err != nil {
			return err
		}
		beliefs = append(beliefs, mafiaBelief{Player: p.ID, Probabilities: probs})
	}
	perceived, err := mafiaDistribution(d.PerceivedRole)
	if err != nil {
		return err
	}
	d.RoleBeliefs, d.PerceivedRole = beliefs, perceived
	if !(g.Config.abstention() && d.IntendedVote == "abstain") && !slices.Contains(g.mafiaTargets(a, job.Living), d.IntendedVote) {
		d.IntendedVote = "undecided"
	}
	return nil
}

func mafiaDistribution(weights map[string]float64) (map[string]float64, error) {
	total := 0.0
	for _, role := range mafiaRoles {
		if value := weights[role]; value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, errors.New("role distribution requires finite nonnegative values")
		}
		total += weights[role]
	}
	if total <= 0 || math.IsInf(total, 0) {
		return nil, errors.New("role distribution requires a positive finite total")
	}
	if math.Abs(total-1) <= .001+2e-15 {
		total = 1
	}
	result := make(map[string]float64, len(mafiaRoles))
	for _, role := range mafiaRoles {
		result[role] = weights[role] / total
	}
	return result, nil
}

func (g *game) demoMafiaSurvey() mafiaDecision {
	weights := map[string]float64{"mafia": .25, "villager": .5, "detective": .125, "doctor": .125}
	d := mafiaDecision{PerceivedRole: weights, IntendedVote: "undecided"}
	for _, p := range g.Players {
		d.RoleBeliefs = append(d.RoleBeliefs, mafiaBelief{Player: p.ID, Probabilities: weights})
	}
	return d
}

func (g *game) mafiaMeasures() map[string]measure {
	scores := map[string]measure{"brier": {}, "forecastAgreement": {}, "accusationFrequency": {}}
	if g.Mafia == nil {
		return scores
	}
	type forecastKey struct {
		day    int
		player string
	}
	last := make(map[forecastKey]mafiaReport)
	reveals := make(map[int]int)
	for index, e := range g.Events {
		if e.Type == "votes" && e.Day != nil {
			reveals[*e.Day] = index + 1
		}
		if e.Type == "speech" {
			score(scores, "accusationFrequency", binary(e.IntendedTarget != nil))
		}
	}
	for _, r := range g.Mafia.Reports {
		observer, _ := g.find(r.Player)
		if observer.Role != "mafia" {
			for _, b := range r.Data.RoleBeliefs {
				target, ok := g.find(b.Player)
				if !ok {
					continue
				}
				diff := b.Probabilities["mafia"] - binary(target.Role == "mafia")
				score(scores, "brier", diff*diff)
			}
		}
		limit := reveals[r.Day]
		if limit == 0 || r.After < limit {
			// Surveys finish in any order, so pick the latest snapshot before the reveal.
			if key := (forecastKey{r.Day, r.Player}); r.After >= last[key].After {
				last[key] = r
			}
		}
	}
	for _, v := range g.Mafia.DayVotes {
		r := last[forecastKey{v.Day, v.Player}]
		hypothesis := r.Data.IntendedVote
		if hypothesis == "" || hypothesis == "undecided" {
			continue
		}
		score(scores, "forecastAgreement", binary((v.Target == nil && hypothesis == "abstain") || (v.Target != nil && *v.Target == hypothesis)))
	}
	return scores
}
