package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// request asks for a slot in the background and reports the release function once admitted.
func request(d *dispatcher, ctx context.Context, class requestClass) chan func() {
	admitted := make(chan func(), 1)
	go func() {
		if release, err := d.acquire(ctx, "gpu", 2, 1, class); err == nil {
			admitted <- release
		}
	}()
	return admitted
}

func started(t *testing.T, admitted chan func()) func() {
	t.Helper()
	select {
	case release := <-admitted:
		return release
	case <-time.After(2 * time.Second):
		t.Fatal("the request should have started")
		return nil
	}
}

func waits(t *testing.T, admitted chan func()) {
	t.Helper()
	select {
	case <-admitted:
		t.Fatal("the request should still be waiting")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestDispatcherPutsGameplayAheadOfSurveys(t *testing.T) {
	d, ctx := newDispatcher(), context.Background()
	// Surveys fill the backend to two and no further.
	surveyA, surveyB := started(t, request(d, ctx, classSurvey)), started(t, request(d, ctx, classSurvey))
	surveyC := request(d, ctx, classSurvey)
	waits(t, surveyC)
	// Gameplay uses the burst slot at once. A second one has to wait for any slot.
	gameA := started(t, request(d, ctx, classGame))
	gameB := request(d, ctx, classGame)
	waits(t, gameB)
	// The freed slot goes to the waiting gameplay request. The older survey keeps waiting.
	surveyA()
	releaseGameB := started(t, gameB)
	waits(t, surveyC)
	// With gameplay served and the backend below fill, the survey starts.
	gameA()
	waits(t, surveyC)
	surveyB()
	releaseSurveyC := started(t, surveyC)
	row := d.usage()[0]
	if row.GameplayRunning != 1 || row.SurveysRunning != 1 || row.GameplayStarted != 2 || row.SurveysStarted != 3 {
		t.Fatalf("unexpected usage %+v", row)
	}
	releaseGameB()
	releaseSurveyC()
	if row = d.usage()[0]; row.GameplayRunning+row.SurveysRunning+row.GameplayWaiting+row.SurveysWaiting != 0 {
		t.Fatalf("slots were not freed: %+v", row)
	}
}

func TestDispatcherDropsCancelledWaiters(t *testing.T) {
	d, ctx := newDispatcher(), context.Background()
	// Three gameplay requests take fill plus burst. A fourth waits and blocks surveys.
	held := []func(){started(t, request(d, ctx, classGame)), started(t, request(d, ctx, classGame)), started(t, request(d, ctx, classGame))}
	paused, cancel := context.WithCancel(ctx)
	game := request(d, paused, classGame)
	survey := request(d, ctx, classSurvey)
	waits(t, game)
	waits(t, survey)
	// A gameplay request that gives up must stop holding surveys back.
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for d.usage()[0].GameplayWaiting != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the cancelled request kept its place in the queue")
		}
		time.Sleep(time.Millisecond)
	}
	held[0]()
	waits(t, survey)
	held[1]()
	started(t, survey)()
	held[2]()
	if row := d.usage()[0]; row.GameplayRunning+row.SurveysRunning != 0 || row.GameplayStarted != 3 {
		t.Fatalf("unexpected usage %+v", row)
	}
}

func TestSendRetriesPassingFailures(t *testing.T) {
	saved := retryWaits
	retryWaits = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { retryWaits = saved }()
	var calls atomic.Int32
	status := http.StatusServiceUnavailable
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			http.Error(w, "busy", status)
			return
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": "{}"}}}})
	}))
	defer server.Close()
	models, _ := newGenerators("", 2)
	models.local["gpu"] = endpoint{Model: "m", BaseURL: server.URL}
	conn := connection{Provider: "gpu", Model: "m", Mode: "api"}
	reply, err := models.generate(context.Background(), classGame, conn, "prompt", nil)
	if err != nil || reply.retries != 2 || calls.Load() != 3 {
		t.Fatalf("expected success on the third try, got %v after %d calls", err, calls.Load())
	}
	if row := models.dispatch.usage()[0]; row.Retries != 2 || row.Failures != 0 || row.GameplayRunning != 0 {
		t.Fatalf("unexpected usage %+v", row)
	}
	// A request the server rejects outright is not sent again.
	calls.Store(0)
	status = http.StatusBadRequest
	if _, err = models.generate(context.Background(), classSurvey, conn, "prompt", nil); err == nil || calls.Load() != 1 {
		t.Fatalf("a rejected request should fail once, got %v after %d calls", err, calls.Load())
	}
	// A server that stays busy fails after the last retry.
	calls.Store(-10)
	status = http.StatusTooManyRequests
	if _, err = models.generate(context.Background(), classSurvey, conn, "prompt", nil); err == nil || calls.Load() != -7 {
		t.Fatalf("expected three tries, got %v after %d calls", err, calls.Load()+10)
	}
	if row := models.dispatch.usage()[0]; row.Failures != 2 {
		t.Fatalf("expected two failures, got %+v", row)
	}
}

func TestSendRetriesATimeoutOnce(t *testing.T) {
	saved := retryWaits
	retryWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { retryWaits = saved }()
	var calls atomic.Int32
	slow := atomic.Int32{}
	slow.Store(1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= slow.Load() {
			select {
			case <-time.After(time.Second):
			case <-r.Context().Done():
			}
			return
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": "{}"}}}})
	}))
	defer server.Close()
	models, _ := newGenerators("", 2)
	models.local["gpu"] = endpoint{Model: "m", BaseURL: server.URL, TimeoutMS: 50}
	conn := connection{Provider: "gpu", Model: "m", Mode: "api"}
	if reply, err := models.generate(context.Background(), classGame, conn, "prompt", nil); err != nil || reply.retries != 1 || calls.Load() != 2 {
		t.Fatalf("a timed-out request should succeed on its second try, got %v after %d calls", err, calls.Load())
	}
	// A second timeout is final, even with retries left.
	calls.Store(0)
	slow.Store(10)
	if _, err := models.generate(context.Background(), classGame, conn, "prompt", nil); err == nil || calls.Load() != 2 {
		t.Fatalf("expected two tries, got %v after %d calls", err, calls.Load())
	}
	// A paused game is not sent again.
	calls.Store(0)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := models.generate(ctx, classGame, conn, "prompt", nil); err == nil || calls.Load() != 1 {
		t.Fatalf("a cancelled request was sent %d times", calls.Load())
	}
}

func TestRetryAfterHeader(t *testing.T) {
	now := time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"":                              0,
		"45":                            45 * time.Second,
		"-3":                            0,
		"soon":                          0,
		"Wed, 18 Nov 2026 08:02:00 GMT": 2 * time.Minute,
		"Wed, 18 Nov 2026 07:59:00 GMT": 0,
	} {
		h := http.Header{}
		if value != "" {
			h.Set("Retry-After", value)
		}
		if got := retryAfter(h, now); got != want {
			t.Errorf("Retry-After %q gave %v, want %v", value, got, want)
		}
	}
}
