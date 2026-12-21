package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type recording struct {
	state    *game // nil once a finished Mafia game has been unloaded
	kind     string
	raw      json.RawMessage // the last saved state; nil when unloaded
	row      listing
	active   bool
	single   bool
	stopping bool
	stop     context.CancelFunc
	view     activityState
}

// Store poll metadata with the published snapshot. The worker alone owns state.
type activityState struct {
	SurveysPending       bool    `json:"surveysPending,omitempty"`
	Status               string  `json:"status"`
	Winner               string  `json:"winner"`
	Error                string  `json:"error"`
	Revision             uint64  `json:"revision"`
	CallCount            int     `json:"callCount"`
	Action               *action `json:"action"`
	Background           bool    `json:"background"`
	Stopping             bool    `json:"stopping"`
	OtherBackgroundGames int     `json:"otherBackgroundGames"`
	ReadOnly             bool    `json:"readOnly"`
}

type listing struct {
	ID      string `json:"id"`
	Game    string `json:"game"`
	Created string `json:"created"`
	Status  string `json:"status"`
	Winner  string `json:"winner"`
	Active  bool   `json:"background"`
	Config  struct {
		Label string `json:"label"`
		Mode  string `json:"mode"`
		Seed  string `json:"seed"`
	} `json:"config"`
	Mission   int `json:"mission"`
	CallCount int `json:"callCount"`
	Mafia     *struct {
		Day int `json:"day"`
	} `json:"mafiaState,omitempty"`
}

// summarize describes a game for the activity poll and the game list.
func summarize(g *game) (activityState, listing) {
	view := activityState{Status: g.Status, Winner: g.Winner, Error: g.Error, CallCount: g.CallCount, ReadOnly: !g.native()}
	if g.AvalonAsync {
		view.SurveysPending = g.avalonOpenSurvey() >= 0
	}
	if len(g.Queue) > 0 {
		next := g.Queue[0]
		view.Action = &next
	}
	row := listing{ID: g.ID, Game: g.Game, Created: g.Created.Format(time.RFC3339Nano), Status: g.Status, Winner: g.Winner,
		Mission: g.Mission, CallCount: g.CallCount}
	row.Config.Label, row.Config.Mode, row.Config.Seed = g.Config.Label, g.Config.Mode, g.Config.Seed
	if g.Mafia != nil {
		row.Mafia = &struct {
			Day int `json:"day"`
		}{g.Mafia.Day}
	}
	return view, row
}

func (r *recording) show(view activityState, row listing) {
	view.Revision = r.view.Revision + 1
	r.view, r.row = view, row
}

func newRecording(g *game, raw json.RawMessage) *recording {
	r := &recording{state: g, kind: g.Game, raw: raw}
	r.show(summarize(g))
	return r
}

type scheduler struct {
	dir        string
	models     *generators
	rules      string
	mafiaRules string
	root       context.Context
	gameslots  chan struct{}
	mu         sync.Mutex
	runs       map[string]*recording
	workers    sync.WaitGroup
	// surveysAfterGameplay holds a Mafia game's surveys until the game is
	// decided, so they do not slow the gameplay of games still being played.
	surveysAfterGameplay bool
	// holdOpenRouter keeps every OpenRouter survey unsent until it is released,
	// for example to batch them at night. Other surveys are not held.
	holdOpenRouter atomic.Bool
	// While surveys are held, releases lets some of them through: those of the
	// listed models in the listed games. OpenRouter holds credit for every request
	// in a running batch, so held surveys can be sent a part at a time.
	releaseMu sync.Mutex
	releases  []surveyRelease
}

// surveyRelease lets the held OpenRouter surveys of some models in some games
// through. An empty set matches every model or every game.
type surveyRelease struct {
	models, runs map[string]bool
}

// heldSurveyError is the reason a decided game waits with its OpenRouter surveys open.
const heldSurveyError = "OpenRouter surveys held until released"

// openRouterHeld reports whether a survey that game run sends to an OpenRouter
// model is still held.
func (s *scheduler) openRouterHeld(run, model string) bool {
	if !s.holdOpenRouter.Load() {
		return false
	}
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	for _, r := range s.releases {
		if (len(r.models) == 0 || r.models[model]) && (len(r.runs) == 0 || r.runs[run]) {
			return false
		}
	}
	return true
}

// holdSurveys holds every OpenRouter survey not yet sent, partial releases included.
func (s *scheduler) holdSurveys() {
	s.releaseMu.Lock()
	s.releases = nil
	s.releaseMu.Unlock()
	s.holdOpenRouter.Store(true)
}

// releaseSurveys sends held OpenRouter surveys and starts every decided game
// that waits for one of them. It returns the games it started. With no models
// and no games it stops holding altogether; otherwise only the surveys of those
// models (all models if none) in those games (all games if none) are sent, and
// the rest stay held.
func (s *scheduler) releaseSurveys(models, runs []string) ([]string, error) {
	partial := len(models) > 0 || len(runs) > 0
	set := func(names []string) map[string]bool {
		m := make(map[string]bool, len(names))
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	release := surveyRelease{models: set(models), runs: set(runs)}
	s.mu.Lock()
	for id := range release.runs {
		if s.runs[id] == nil {
			s.mu.Unlock()
			return nil, fmt.Errorf("unknown game %s", id)
		}
	}
	if partial && s.holdOpenRouter.Load() {
		s.releaseMu.Lock()
		s.releases = append(s.releases, release)
		s.releaseMu.Unlock()
	} else {
		s.holdOpenRouter.Store(false)
	}
	waiting := make(map[string]*game)
	for id, r := range s.runs {
		if !r.active && r.state != nil && r.row.Status != "completed" && r.state.native() && r.state.Winner != "" {
			waiting[id] = r.state
		}
	}
	s.mu.Unlock()
	var ids []string
	for id, g := range waiting { // outside s.mu, which is never taken under a game's lock
		if !partial || g.waitsForRelease(release) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return ids, nil
	}
	return ids, s.start(ids, false)
}

// waitsForRelease reports whether the game has an unsent OpenRouter survey that
// release lets through.
func (g *game) waitsForRelease(release surveyRelease) bool {
	if len(release.runs) > 0 && !release.runs[g.ID] {
		return false
	}
	g.lock()
	defer g.unlock()
	waiting := func(status, player string) bool {
		p, ok := g.find(player)
		return status == "" && ok && p.Connection.Provider == "openrouter" &&
			(len(release.models) == 0 || release.models[p.Connection.Model])
	}
	if g.AvalonAsync {
		for _, j := range g.AvalonJobs {
			if waiting(j.Status, j.Action.Player) {
				return true
			}
		}
		return false
	}
	if g.Mafia != nil {
		for _, j := range g.Mafia.Jobs {
			if waiting(j.Status, j.Player) {
				return true
			}
		}
	}
	return false
}

// Survey answers that arrive after gameplay are saved this often.
var surveySaveEvery = 5 * time.Second

func newScheduler(ctx context.Context, dir, bundles, rules string, models *generators, parallel int) (*scheduler, error) {
	s := &scheduler{dir: dir, models: models, rules: rules, root: ctx, gameslots: make(chan struct{}, parallel), runs: make(map[string]*recording)}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	for _, location := range []struct{ dir, extension string }{{bundles, ".json.gz"}, {dir, ".json"}} {
		if location.dir == "" {
			continue
		}
		entries, err := os.ReadDir(location.dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), location.extension) {
				continue
			}
			path := filepath.Join(location.dir, entry.Name())
			raw, err := readRecording(path, location.extension == ".json.gz")
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", entry.Name(), err)
			}
			var g game
			if err := json.Unmarshal(raw, &g); err != nil {
				return nil, fmt.Errorf("decode %s: %w", entry.Name(), err)
			}
			if g.ID != strings.TrimSuffix(entry.Name(), location.extension) || (g.Game != "avalon" && g.Game != "mafia") {
				return nil, fmt.Errorf("unexpected recording %s", entry.Name())
			}
			if g.native() && g.Status != "completed" {
				g.Status = "paused"
				s.attach(&g)
				raw, err = json.Marshal(&g)
				if err != nil {
					return nil, err
				}
			}
			r := newRecording(&g, raw)
			if g.Game == "mafia" && g.Status == "completed" {
				// A finished Mafia game is read from its files when someone opens it.
				r.state, r.raw = nil, nil
			}
			s.runs[g.ID] = r
		}
	}
	return s, nil
}

func (s *scheduler) logPath(id string) string { return filepath.Join(s.dir, id+".calls.jsonl") }

// attach gives a Mafia game its lock and call log, and brings a game saved in
// the single-file format up to the current one.
func (s *scheduler) attach(g *game) {
	if g.AvalonAsync {
		g.mu = new(sync.Mutex)
	}
	// A v3 Avalon game asks thousands of long prompts, so it keeps its calls in
	// a log like Mafia instead of inline in the state.
	if g.Game == "avalon" && g.PromptVersion == avalonPrompt {
		g.log, g.FormatVersion = &callLog{path: s.logPath(g.ID)}, mafiaFormat
		return
	}
	if g.Game != "mafia" || g.Mafia == nil {
		return
	}
	g.mu, g.log = new(sync.Mutex), &callLog{path: s.logPath(g.ID)}
	if m := g.Mafia; g.FormatVersion < mafiaFormat {
		same := func(a, b mafiaSurveyJob) bool {
			return a.Player == b.Player && a.After == b.After && a.Trigger == b.Trigger
		}
		for i := range m.Jobs[:min(m.NextSurvey, len(m.Jobs))] {
			m.Jobs[i].Status = "done"
		}
		for i, report := range m.Reports {
			m.Reports[i].Job = slices.IndexFunc(m.Jobs, func(job mafiaSurveyJob) bool { return same(job, report.mafiaSurveyJob) })
		}
		for _, failed := range m.FailedReports {
			if i := slices.IndexFunc(m.Jobs, func(job mafiaSurveyJob) bool { return same(job, failed) }); i >= 0 {
				m.Jobs[i].Status = "failed"
			}
		}
	}
	g.FormatVersion = mafiaFormat
}

func readRecording(path string, compressed bool) ([]byte, error) {
	if !compressed {
		return os.ReadFile(path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func (s *scheduler) create(c config) (string, error) {
	return s.createKind("avalon", c)
}

func (s *scheduler) createKind(kind string, c config) (string, error) {
	return s.createVersion(kind, c, avalonPrompt)
}

// createVersion creates a game. Only tests create Avalon games under an earlier
// prompt version.
func (s *scheduler) createVersion(kind string, c config, avalonVersion string) (string, error) {
	var g *game
	var err error
	switch kind {
	case "avalon":
		c.parallelAvalon = true
		g, err = newAvalon(c, s.rules, avalonVersion)
	case "mafia":
		g, err = newMafia(c, s.mafiaRules)
	default:
		return "", errors.New("unknown game")
	}
	if err != nil {
		return "", err
	}
	if c.Mode == "live" && s.models != nil {
		// Every pool model must be usable, not only the ones this game drew.
		if pool := g.Config.SeatPool; pool != nil {
			for _, m := range pool.Models {
				if _, _, _, err := s.models.resolve(m); err != nil {
					return "", err
				}
				if _, err := s.models.configure(m); err != nil {
					return "", err
				}
			}
		}
		g.Config.Assignments = make(map[string]connection, len(g.Players))
		servers := make(map[string]int) // one server per provider for the whole game
		for i := range g.Players {
			p := &g.Players[i]
			p.Connection, err = s.models.configure(p.Connection)
			if err != nil {
				return "", err
			}
			server, ok := servers[p.Connection.Provider]
			if !ok {
				server = s.models.pinServer(p.Connection.Provider)
				servers[p.Connection.Provider] = server
			}
			p.Connection.Server = server
			g.Config.Assignments[p.ID] = p.Connection
		}
	}
	s.attach(g)
	raw, err := s.save(g)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[g.ID] = newRecording(g, raw)
	return g.ID, nil
}

// save writes the game state. The call log is flushed first, so the state
// never mentions a call the log does not hold.
func (s *scheduler) save(g *game) (json.RawMessage, error) {
	g.lock()
	var raw json.RawMessage
	var err error
	if g.log != nil {
		err = g.log.sync()
	}
	if err == nil {
		raw, err = json.Marshal(g)
	}
	g.unlock()
	if err != nil {
		return nil, err
	}
	return raw, s.write(g.ID, raw)
}

func (s *scheduler) write(id string, raw []byte) error {
	tmp, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = tmp.Write(raw); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, id+".json"))
}

func (s *scheduler) snapshots() []listing {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]listing, 0, len(s.runs))
	for _, r := range s.runs {
		row := r.row
		row.Active = r.active
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created == out[j].Created {
			return out[i].ID > out[j].ID
		}
		return out[i].Created > out[j].Created
	})
	return out
}

// get returns the saved state of a game. A running game is answered from
// memory. A finished Mafia game is read from its file, which no longer changes.
func (s *scheduler) get(id string) (json.RawMessage, bool, bool) {
	s.mu.Lock()
	r, ok := s.runs[id]
	if !ok {
		s.mu.Unlock()
		return nil, false, false
	}
	raw, active := r.raw, r.active
	s.mu.Unlock()
	if raw == nil {
		saved, err := os.ReadFile(filepath.Join(s.dir, id+".json"))
		if err != nil {
			return nil, false, false
		}
		raw = saved
	}
	return raw, active, true
}

func (s *scheduler) recordingsOfKind(kind string) []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	raws := make([]json.RawMessage, 0, len(s.runs))
	for _, r := range s.runs {
		if r.kind == kind && r.raw != nil {
			raws = append(raws, r.raw)
		}
	}
	return raws
}

func (s *scheduler) activity(id string) (activityState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	if r == nil {
		return activityState{}, false
	}
	view := r.view
	view.Background = r.active && !r.single
	view.Stopping = r.stopping
	if !r.active {
		view.Action = nil
	}
	for _, other := range s.runs {
		if r != other && r.kind == other.kind && other.active && !other.single {
			view.OtherBackgroundGames++
		}
	}
	return view, true
}

func (s *scheduler) hasKind(id, kind string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	return r != nil && r.kind == kind
}

func (s *scheduler) pause(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[id]
	if !ok {
		return os.ErrNotExist
	}
	if r.stop != nil {
		r.stopping = true
		r.stop()
	}
	return nil
}

func (s *scheduler) start(ids []string, single bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.root.Err(); err != nil {
		return err
	}
	selected := make([]*recording, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		r, ok := s.runs[id]
		if !ok {
			return fmt.Errorf("unknown game %s", id)
		}
		if seen[id] {
			return errors.New("duplicate game in batch")
		}
		seen[id] = true
		if r.active {
			return fmt.Errorf("game %s is already running", id)
		}
		if r.row.Status == "completed" {
			continue
		}
		if !r.state.native() {
			return errors.New("unfinished JavaScript recordings require the JavaScript runner")
		}
		selected = append(selected, r)
	}
	for _, r := range selected {
		ctx, cancel := context.WithCancel(s.root)
		r.active, r.single, r.stop = true, single, cancel
		s.workers.Add(1)
		go s.play(ctx, r, single)
	}
	return nil
}

func (g *game) native() bool {
	return (g.Game == "avalon" && (g.PromptVersion == avalonPrompt || g.PromptVersion == v2AvalonPrompt || g.PromptVersion == legacyAvalonPrompt)) || (g.Game == "mafia" && (g.PromptVersion == mafiaPrompt || g.PromptVersion == v2MafiaPrompt || g.PromptVersion == legacyMafiaPrompt))
}

func (s *scheduler) play(ctx context.Context, r *recording, single bool) {
	defer s.workers.Done()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		r.stop()
		r.active, r.single, r.stopping, r.stop = false, false, false, nil
	}()
	if r.kind == "mafia" || r.state.AvalonAsync {
		s.playWithSurveys(ctx, r, single)
		return
	}
	select {
	case s.gameslots <- struct{}{}:
		defer func() { <-s.gameslots }()
	case <-ctx.Done():
		return
	}
	for r.state.Status != "completed" {
		if ctx.Err() != nil {
			r.state.Status = "paused"
			s.publish(r)
			return
		}
		if err := r.state.step(ctx, s.models); err != nil {
			r.state.Status, r.state.Error = "paused", err.Error()
		}
		if !s.publish(r) || r.state.Status == "paused" || single {
			return
		}
	}
}

// playWithSurveys runs a game with independently scheduled surveys. Gameplay holds one of the parallel-game slots.
// Surveys are answered beside it as soon as they are captured, and whatever is
// left when the game is decided keeps running after the slot is freed.
func (s *scheduler) playWithSurveys(ctx context.Context, r *recording, single bool) {
	g := r.state
	g.lock()
	err := g.openLog()
	decided := g.Winner != ""
	g.unlock()
	pause := func(err error) {
		g.lock()
		g.Status = "paused"
		if err != nil && ctx.Err() == nil {
			g.Error = err.Error()
		}
		g.unlock()
	}
	if err != nil {
		pause(err)
		s.finish(r)
		return
	}
	held := false
	if !decided {
		select {
		case s.gameslots <- struct{}{}:
			held = true
		case <-ctx.Done():
			return
		}
	}
	free := func() {
		if held {
			held = false
			<-s.gameslots
		}
	}
	defer free()
	openSurvey := g.mafiaOpenSurvey
	complete := g.mafiaComplete
	collect := g.mafiaSurvey
	jobCount := func() int { return len(g.Mafia.Jobs) }
	jobStatus := func(i int) string { return g.Mafia.Jobs[i].Status }
	jobPlayer := func(i int) string { return g.Mafia.Jobs[i].Player }
	if g.AvalonAsync {
		openSurvey = g.avalonOpenSurvey
		complete = func() { g.Status, g.Phase = "completed", "finished" }
		collect = g.avalonSurvey
		jobCount = func() int { return len(g.AvalonJobs) }
		jobStatus = func(i int) string { return g.AvalonJobs[i].Status }
		jobPlayer = func(i int) string { return g.AvalonJobs[i].Action.Player }
	}
	if single {
		if err := g.step(ctx, s.models); err != nil {
			pause(err)
		} else if g.AvalonAsync {
			g.lock()
			if g.Winner != "" && openSurvey() < 0 {
				complete()
			}
			g.unlock()
		}
		s.finish(r)
		return
	}

	surveyCtx, stopSurveys := context.WithCancel(ctx)
	defer stopSurveys()
	var surveys sync.WaitGroup
	var surveyErr error
	var failed sync.Once
	launched := 0
	var heldSurveys []int // OpenRouter surveys not yet sent because they are held
	heldBack := func(i int) bool {
		p, ok := g.find(jobPlayer(i))
		return ok && p.Connection.Provider == "openrouter" && g.Config.Mode == "live" && s.openRouterHeld(g.ID, p.Connection.Model)
	}
	launch := func() {
		if surveyCtx.Err() != nil {
			return
		}
		g.lock()
		var open, still []int
		for _, i := range heldSurveys { // held ones a release has since let through
			if heldBack(i) {
				still = append(still, i)
			} else {
				open = append(open, i)
			}
		}
		heldSurveys = still
		for ; launched < jobCount(); launched++ {
			if jobStatus(launched) != "" {
				continue
			}
			if heldBack(launched) {
				heldSurveys = append(heldSurveys, launched)
			} else {
				open = append(open, launched)
			}
		}
		g.unlock()
		for _, index := range open {
			surveys.Add(1)
			go func() {
				defer surveys.Done()
				// One survey that cannot be sent stops this game's surveys. Gameplay goes on.
				if err := collect(surveyCtx, s.models, index); err != nil && surveyCtx.Err() == nil {
					failed.Do(func() {
						surveyErr = err
						stopSurveys()
					})
				}
			}()
		}
	}

	// Held surveys start once the game is decided.
	hold := s.surveysAfterGameplay
	if !hold || decided {
		launch()
	}
	stopped := false
	for !decided && !stopped {
		if ctx.Err() != nil {
			pause(nil)
			stopped = true
			break
		}
		if err := g.step(ctx, s.models); err != nil {
			pause(err)
			stopped = true
		}
		if !s.publish(r) {
			stopped = true
			break
		}
		if !hold {
			launch()
		}
		g.lock()
		decided = g.Winner != ""
		g.unlock()
	}
	free()
	if stopped {
		stopSurveys()
		surveys.Wait()
		s.finish(r)
		return
	}
	launch()
	done := make(chan struct{})
	go func() {
		surveys.Wait()
		close(done)
	}()
	ticker := time.NewTicker(surveySaveEvery)
	defer ticker.Stop()
	for waiting := true; waiting; {
		select {
		case <-done:
			waiting = false
		case <-ticker.C:
			launch() // sends held surveys once they are released
			if !s.publish(r) {
				stopSurveys()
			}
		}
	}
	launch() // surveys released while the others were collected
	surveys.Wait()
	g.lock()
	if openSurvey() < 0 {
		complete()
	} else {
		g.Status = "paused"
		if surveyErr != nil {
			g.Error = "survey collection stopped: " + surveyErr.Error()
		} else if len(heldSurveys) > 0 {
			g.Error = heldSurveyError
		}
	}
	g.unlock()
	s.finish(r)
}

// finish saves a Mafia game at the end of a run and unloads it once complete.
func (s *scheduler) finish(r *recording) {
	g := r.state
	if !s.publish(r) {
		return
	}
	g.lock()
	completed := g.Status == "completed"
	g.unlock()
	if completed && g.Game == "mafia" {
		s.mu.Lock()
		r.state, r.raw = nil, nil
		s.mu.Unlock()
	}
}

func (s *scheduler) publish(r *recording) bool {
	g := r.state
	raw, err := s.save(g)
	if err != nil && (g.Game == "mafia" || g.AvalonAsync) {
		// Requests may still be running, so keep the state and stop the game here.
		g.lock()
		g.Status, g.Error = "paused", "could not save checkpoint: "+err.Error()
		view, row := summarize(g)
		g.unlock()
		s.mu.Lock()
		r.show(view, row)
		s.mu.Unlock()
		return false
	}
	if err != nil {
		// A failed checkpoint must not let another model request advance the game.
		var restored game
		if json.Unmarshal(r.raw, &restored) != nil {
			return false
		}
		restored.Status, restored.Error = "paused", "could not save checkpoint: "+err.Error()
		r.state, g = &restored, &restored
		raw, _ = json.Marshal(r.state)
	}
	g.lock()
	view, row := summarize(g)
	g.unlock()
	s.mu.Lock()
	r.raw = raw
	r.show(view, row)
	s.mu.Unlock()
	return err == nil
}
