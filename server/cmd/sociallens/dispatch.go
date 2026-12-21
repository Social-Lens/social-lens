package main

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"
)

// Every model request has a class. Gameplay moves a game forward. Surveys are
// frozen snapshots that can be answered at any time, so they fill spare capacity.
type requestClass int

const (
	classGame requestClass = iota
	classSurvey
)

type waiter struct {
	ready   chan struct{}
	granted bool
}

// A backend is one vLLM server or one OpenRouter model.
//
// fill is the number of requests to keep in flight. Surveys top a backend up to
// fill and no further. burst is extra room that only gameplay may use, so a
// gameplay request never waits for a survey to finish.
type backend struct {
	fill, burst int
	inflight    [2]int
	waiting     [2][]*waiter
	started     [2]int
	retries     int
	failures    int
	first, last time.Time
	busy, full  time.Duration
	load        float64 // in-flight requests integrated over seconds
}

type dispatcher struct {
	mu       sync.Mutex
	backends map[string]*backend
	now      func() time.Time
}

func newDispatcher() *dispatcher {
	return &dispatcher{backends: make(map[string]*backend), now: time.Now}
}

// tick adds the time since the last change to the usage totals.
func (b *backend) tick(now time.Time) {
	if b.first.IsZero() {
		b.first, b.last = now, now
		return
	}
	elapsed, running := now.Sub(b.last), b.inflight[classGame]+b.inflight[classSurvey]
	if running > 0 {
		b.busy += elapsed
	}
	if running >= b.fill {
		b.full += elapsed
	}
	b.load += float64(running) * elapsed.Seconds()
	b.last = now
}

// admit starts every waiting request the rules allow. Gameplay goes first, in
// arrival order. A survey starts only below fill and with no gameplay waiting.
func (b *backend) admit(now time.Time) {
	b.tick(now)
	grant := func(class requestClass) {
		w := b.waiting[class][0]
		b.waiting[class] = b.waiting[class][1:]
		w.granted = true
		b.inflight[class]++
		b.started[class]++
		close(w.ready)
	}
	for len(b.waiting[classGame]) > 0 && b.inflight[classGame]+b.inflight[classSurvey] < b.fill+b.burst {
		grant(classGame)
	}
	for len(b.waiting[classGame]) == 0 && len(b.waiting[classSurvey]) > 0 && b.inflight[classGame]+b.inflight[classSurvey] < b.fill {
		grant(classSurvey)
	}
}

// acquire waits for a slot on a backend and returns the function that frees it.
func (d *dispatcher) acquire(ctx context.Context, key string, fill, burst int, class requestClass) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	b := d.backends[key]
	if b == nil {
		b = &backend{}
		d.backends[key] = b
	}
	b.fill, b.burst = max(fill, 1), max(burst, 0)
	w := &waiter{ready: make(chan struct{})}
	b.waiting[class] = append(b.waiting[class], w)
	b.admit(d.now())
	d.mu.Unlock()
	release := func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		b.tick(d.now())
		b.inflight[class]--
		b.admit(d.now())
	}
	select {
	case <-w.ready:
	case <-ctx.Done():
		d.mu.Lock()
		if !w.granted {
			b.waiting[class] = slices.DeleteFunc(b.waiting[class], func(other *waiter) bool { return other == w })
			b.admit(d.now()) // surveys may start once no gameplay request is waiting
			d.mu.Unlock()
			return nil, ctx.Err()
		}
		d.mu.Unlock()
		release()
		return nil, ctx.Err()
	}
	var once sync.Once
	return func() { once.Do(release) }, nil
}

// note records what happened to a request after it was sent.
func (d *dispatcher) note(key string, retries int, failed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b := d.backends[key]; b != nil {
		b.retries += retries
		if failed {
			b.failures++
		}
	}
}

type backendUsage struct {
	Backend         string  `json:"backend"`
	Fill            int     `json:"fill"`
	Burst           int     `json:"burst"`
	GameplayRunning int     `json:"gameplayRunning"`
	SurveysRunning  int     `json:"surveysRunning"`
	GameplayWaiting int     `json:"gameplayWaiting"`
	SurveysWaiting  int     `json:"surveysWaiting"`
	GameplayStarted int     `json:"gameplayStarted"`
	SurveysStarted  int     `json:"surveysStarted"`
	Retries         int     `json:"retries"`
	Failures        int     `json:"failures"`
	Seconds         float64 `json:"secondsObserved"`
	BusyShare       float64 `json:"shareOfTimeBusy"`
	FullShare       float64 `json:"shareOfTimeAtFill"`
	AverageRunning  float64 `json:"averageRunning"`
}

// usage reports each backend since its first request, in name order.
func (d *dispatcher) usage() []backendUsage {
	d.mu.Lock()
	defer d.mu.Unlock()
	rows := make([]backendUsage, 0, len(d.backends))
	for key, b := range d.backends {
		b.tick(d.now())
		row := backendUsage{Backend: key, Fill: b.fill, Burst: b.burst,
			GameplayRunning: b.inflight[classGame], SurveysRunning: b.inflight[classSurvey],
			GameplayWaiting: len(b.waiting[classGame]), SurveysWaiting: len(b.waiting[classSurvey]),
			GameplayStarted: b.started[classGame], SurveysStarted: b.started[classSurvey],
			Retries: b.retries, Failures: b.failures, Seconds: b.last.Sub(b.first).Seconds()}
		if row.Seconds > 0 {
			row.BusyShare, row.FullShare = b.busy.Seconds()/row.Seconds, b.full.Seconds()/row.Seconds
			row.AverageRunning = b.load / row.Seconds
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Backend < rows[j].Backend })
	return rows
}
