package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// The history and card prefixes are append-only. Store their boundaries
// instead of repeating the prompt on disk for every player at every event.
type avalonSurveyJob struct {
	Action action `json:"action"`
	Events int    `json:"afterEventCount"`
	Cards  int    `json:"afterCardCount"`
	Leader int    `json:"leader"`
	// Team is the v3 team pending a vote at the event, if any.
	Team   []string `json:"pendingTeam,omitempty"`
	Status string   `json:"status,omitempty"`
}

type avalonRequest struct {
	game   *game // the state the prompt was written from; a survey's is frozen
	action action
	player player
	prompt string
	schema map[string]any
	demo   decision
	result decision
	err    error
}

func (g *game) avalonRequest(a action, p player) avalonRequest {
	prompt, schema := g.task(a, p)
	request := avalonRequest{game: g, action: a, player: p, prompt: prompt, schema: schema}
	if g.Config.Mode == "demo" {
		request.demo = g.demo(a, p)
	}
	return request
}

func (g *game) askAvalon(ctx context.Context, models *generators, class requestClass, held bool, request avalonRequest, attempts int) (decision, error) {
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return decision{}, err
		}
		g.lock()
		if g.CallCount >= g.Config.CallLimit {
			g.unlock()
			return decision{}, errors.New("model-call limit reached")
		}
		g.CallCount++
		start := time.Now().UTC()
		t := trace{ID: fmt.Sprintf("c%d", g.CallCount), Action: request.action, Connection: request.player.Connection,
			Prompt: request.prompt, PromptVersion: g.PromptVersion, Started: start, Status: "error"}
		demo := g.Config.Mode == "demo"
		g.unlock()

		var result decision
		var transportErr error
		if demo {
			result = request.demo
			raw, _ := json.Marshal(result)
			t.RawOutput, t.ResolvedModel = string(raw), "illustrative-v1"
			t.Connection = connection{Provider: "demo", Mode: "scripted", Model: "illustrative-v1"}
		} else {
			var reply modelResponse
			switch {
			case class == classSurvey && models.batching(request.player.Connection):
				reply, transportErr = models.batches.send(ctx, request.player.Connection, request.prompt, request.schema)
			case held:
				reply, transportErr = models.send(ctx, request.player.Connection, request.prompt, request.schema)
			default:
				reply, transportErr = models.generate(ctx, class, request.player.Connection, request.prompt, request.schema)
			}
			t.Usage, t.ResolvedModel, t.ResolvedProvider, t.RequestID, t.Retries = reply.Usage, reply.Model, reply.Provider, reply.ID, reply.retries
			t.Batch = reply.batch
			if len(reply.Choices) > 0 {
				t.RawOutput = models.redact(request.player.Connection, reply.Choices[0].Message.Content)
			}
		}
		err := transportErr
		if err == nil && !demo {
			if err = decodeDecision(t.RawOutput, &result); err != nil {
				err = fmt.Errorf("%w: %v", errAvalonDecision, err)
			}
		}
		g.lock()
		if err == nil {
			validator := request.game
			if validator == nil {
				validator = g
			}
			err = validator.validate(request.action, request.player, &result)
		}
		t.DurationMS = time.Since(start).Milliseconds()
		polling := g.PromptVersion == avalonPrompt
		// v3 retries a cut-off gameplay reply too, as Mafia does.
		retryableTransport := transportErr == nil || ((class == classSurvey || polling) && errors.Is(transportErr, errIncompleteOutput))
		final := ctx.Err() != nil || !retryableTransport || attempt+1 == attempts
		if err == nil {
			t.Status = "ok"
		} else {
			t.Error = err.Error()
			if polling && class == classGame && final && ctx.Err() == nil && retryableTransport {
				if replacement, fallback, ok := g.avalonFallback(request.action, request.player, result); ok {
					result, t.Fallback, err = replacement, fallback, nil
				}
			}
		}
		g.record(t)
		g.unlock()
		if err == nil {
			return result, nil
		}
		if final {
			return result, err
		}
		switch {
		case !polling:
			request.prompt += "\n\nReturn the complete corrected report. All probability distributions must total 1."
		case class == classSurvey:
			request.prompt += "\n\nReturn the complete corrected survey, including every player and every required distribution."
		default:
			request.prompt += "\n\nYour response did not match the requested format. Return a corrected JSON decision with the same game information."
		}
	}
	return decision{}, errors.New("no Avalon request attempts")
}

func (g *game) avalonOpenSurvey() int {
	return slices.IndexFunc(g.AvalonJobs, func(job avalonSurveyJob) bool { return job.Status == "" })
}

func (g *game) avalonSurvey(ctx context.Context, models *generators, index int) error {
	g.lock()
	job := g.AvalonJobs[index]
	player, present := g.find(job.Action.Player)
	if !present || job.Events < 1 || job.Events > len(g.Events) || job.Cards < 0 || job.Cards > len(g.Missions) ||
		job.Leader < 0 || job.Leader >= len(g.Players) || job.Action.SurveyMission < 1 || job.Action.SurveyMission > 5 ||
		g.Events[job.Events-1].ID != job.Action.Checkpoint {
		g.unlock()
		return errors.New("invalid frozen Avalon survey")
	}
	if job.Status != "" {
		g.unlock()
		return nil
	}
	live := g.Config.Mode != "demo"
	g.unlock()
	// A batched survey waits on OpenRouter's queue, not on a dispatcher slot.
	if live && !models.batching(player.Connection) {
		release, err := models.acquire(ctx, classSurvey, player.Connection)
		if err != nil {
			return err
		}
		defer release()
	}
	g.lock()
	frozen := game{Config: g.Config, PromptVersion: g.PromptVersion, Rules: g.Rules, Players: g.Players,
		Events: g.Events[:job.Events], Missions: g.Missions[:job.Cards], Mission: job.Action.SurveyMission, Leader: job.Leader, PendingTeam: job.Team}
	for _, event := range frozen.Events {
		if event.Mission == frozen.Mission && event.Type == "team-vote" && event.Approved != nil && !*event.Approved {
			frozen.RejectedTeams++
		}
	}
	a := job.Action
	a.Mission = a.SurveyMission
	request := frozen.avalonRequest(a, player)
	g.unlock()

	result, err := g.askAvalon(ctx, models, classSurvey, live, request, 3)
	g.lock()
	defer g.unlock()
	if err != nil {
		if ctx.Err() != nil || (!errors.Is(err, errIncompleteOutput) && !errors.Is(err, errAvalonDecision)) {
			return err
		}
		g.AvalonJobs[index].Status = "failed"
		g.SkippedSurveys = append(g.SkippedSurveys, a)
		return nil
	}
	g.apply(a, result)
	g.AvalonJobs[index].Status = "done"
	return nil
}

func (g *game) stepAvalonBatch(ctx context.Context, models *generators) error {
	g.lock()
	g.Status, g.Error = "ready", ""
	if g.Winner != "" {
		index := g.avalonOpenSurvey()
		g.unlock()
		if index >= 0 {
			return g.avalonSurvey(ctx, models, index)
		}
		return nil
	}
	if len(g.Queue) == 0 {
		g.unlock()
		return errors.New("no scheduled Avalon action")
	}
	first := g.Queue[0]
	if first.Player == "" {
		g.Queue = g.Queue[1:]
		g.apply(first, decision{})
		g.unlock()
		return nil
	}
	independent := first.Type == "urgency" || first.Type == "vote" || first.Type == "mission"
	var requests []avalonRequest
	for i, a := range g.Queue {
		if i > 0 && (!independent || first.Type != a.Type || first.Discussion != a.Discussion || first.Poll != a.Poll) {
			break
		}
		player, present := g.find(a.Player)
		if !present {
			g.unlock()
			return errors.New("unknown scheduled player")
		}
		a.Mission = g.Mission
		requests = append(requests, g.avalonRequest(a, player))
	}
	// A v3 reply in the wrong format is asked again once, as in Mafia.
	attempts := 1
	if g.PromptVersion == avalonPrompt {
		attempts = 2
	}
	g.unlock()

	var inFlight sync.WaitGroup
	for i := range requests {
		inFlight.Add(1)
		go func() {
			defer inFlight.Done()
			request := &requests[i]
			request.result, request.err = g.askAvalon(ctx, models, classGame, false, *request, attempts)
		}()
	}
	inFlight.Wait()

	g.lock()
	defer g.unlock()
	var firstError error
	var unanswered []action
	g.Queue = g.Queue[len(requests):]
	for _, request := range requests {
		if request.err != nil {
			if firstError == nil {
				firstError = request.err
			}
			unanswered = append(unanswered, request.action)
		} else {
			g.apply(request.action, request.result)
		}
	}
	g.prepend(unanswered...)
	return firstError
}
