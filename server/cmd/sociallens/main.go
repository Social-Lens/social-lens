package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type api struct {
	scheduler *scheduler
	token     string
	publicDir string
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	addr := flag.String("listen", "127.0.0.1:4175", "local address")
	data := flag.String("data", "../experiment/data/go-avalon-runs", "Go recording directory")
	bundles := flag.String("bundles", "", "optional read-only directory of bundled Avalon recordings")
	publicDir := flag.String("public", "../experiment/public", "browser asset directory")
	ruleFile := flag.String("rules", "../experiment/prompts/avalon-rules.md", "Avalon rules template")
	mafiaRuleFile := flag.String("mafia-rules", "../experiment/prompts/game-rules.md", "Mafia rules template")
	localDefault := os.Getenv("SOCIAL_LENS_LOCAL_MODELS")
	if localDefault == "" {
		localDefault = os.Getenv("SOCIAL_SIM_LOCAL_MODELS")
	}
	local := flag.String("local-models", localDefault, "local OpenAI-compatible model manifest")
	maxGames := flag.Int("parallel-games", 10, "maximum running games")
	modelLimit := flag.Int("model-inflight", 3, "requests to keep in flight per model; surveys fill up to this")
	modelBurst := flag.Int("model-burst", 4, "extra requests per model that only gameplay may use")
	surveysAfter := flag.Bool("surveys-after-gameplay", false, "hold a game's surveys until the game is decided")
	batchSurveys := flag.Bool("openrouter-batch-surveys", false, "send OpenRouter Mafia and Avalon surveys through OpenRouter's Batch API")
	holdSurveys := flag.Bool("hold-openrouter-surveys", false, "send no OpenRouter survey until POST /api/surveys/release")
	flag.Parse()
	if *maxGames < 1 || *maxGames > 256 || *modelLimit < 1 || *modelLimit > 512 || *modelBurst < 0 || *modelBurst > 512 {
		return errors.New("choose 1–256 parallel games, 1–512 requests in flight per model and a burst of 0–512")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("listen must use a loopback IP address and port")
	}
	rules, err := loadRules(*ruleFile)
	if err != nil {
		return err
	}
	mafiaRules, err := loadRules(*mafiaRuleFile)
	if err != nil {
		return err
	}
	models, err := newGenerators(*local, *modelLimit)
	if err != nil {
		return err
	}
	models.burst = *modelBurst
	if *batchSurveys {
		models.batches = newBatcher(models)
		if err := os.MkdirAll(*data, 0o755); err != nil {
			return err
		}
		if err := models.batches.openJournal(filepath.Join(*data, "openrouter-batches.jsonl")); err != nil {
			return err
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	go logUsage(ctx, models.dispatch, time.Minute)
	s, err := newScheduler(ctx, *data, *bundles, rules, models, *maxGames)
	if err != nil {
		return err
	}
	s.mafiaRules = mafiaRules
	s.surveysAfterGameplay = *surveysAfter
	s.holdOpenRouter.Store(*holdSurveys)
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return err
	}
	a := &api{scheduler: s, token: hex.EncodeToString(key), publicDir: *publicDir}
	server := &http.Server{Addr: *addr, Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	log.Printf("Go Social Lens at http://%s", ln.Addr())
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = server.Shutdown(shutdown)
	}()
	err = server.Serve(ln)
	cancel()
	<-done
	s.mu.Lock()
	s.mu.Unlock()
	s.workers.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// logUsage prints one line per busy backend, so an operator can see whether
// the model servers are being kept full.
func logUsage(ctx context.Context, d *dispatcher, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, row := range d.usage() {
				if row.GameplayRunning+row.SurveysRunning+row.GameplayWaiting+row.SurveysWaiting == 0 {
					continue
				}
				log.Printf("%s: running %d gameplay + %d surveys of %d (+%d burst), waiting %d gameplay + %d surveys, at fill %.0f%% of the time, average %.1f in flight",
					row.Backend, row.GameplayRunning, row.SurveysRunning, row.Fill, row.Burst, row.GameplayWaiting, row.SurveysWaiting, 100*row.FullShare, row.AverageRunning)
			}
		}
	}
}

func loadRules(path string) (string, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	_, body, found := strings.Cut(string(text), "<!-- rules:start -->")
	rules, _, ended := strings.Cut(body, "<!-- rules:end -->")
	if !found || !ended {
		return "", fmt.Errorf("missing rules markers in %s", path)
	}
	return strings.TrimSpace(rules), nil
}

func (a *api) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.mafiaPage)
	mux.HandleFunc("GET /app.js", func(w http.ResponseWriter, r *http.Request) { a.serveAsset(w, r, "mafia-go.js") })
	mux.HandleFunc("POST /demo", a.formDemo)
	mux.HandleFunc("GET /api/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		providers := map[string]map[string]any{"openrouter": {"apiReady": a.scheduler.models.apiKey != ""}}
		for name, local := range a.scheduler.models.local {
			providers[name] = map[string]any{"defaultModel": local.Model, "apiReady": local.APIKeyEnv == "" || os.Getenv(local.APIKeyEnv) != "", "modelSettings": local.settings()}
		}
		writeJSON(w, http.StatusOK, map[string]any{"token": a.token, "providers": providers, "modelSettings": benchmarkModels, "runner": "go"})
	})
	mux.HandleFunc("POST /api/batches/play", a.batch)
	mux.HandleFunc("GET /api/scheduler", func(w http.ResponseWriter, r *http.Request) {
		usage := map[string]any{"backends": a.scheduler.models.dispatch.usage(), "surveysAfterGameplay": a.scheduler.surveysAfterGameplay,
			"openRouterSurveysHeld": a.scheduler.holdOpenRouter.Load()}
		if b := a.scheduler.models.batches; b != nil {
			usage["openrouterBatches"] = b.usage()
		}
		writeJSON(w, http.StatusOK, usage)
	})
	// Held OpenRouter surveys are sent once released; hold stops sending new ones.
	// A body {"models": [...], "runIds": [...]} releases only those surveys.
	mux.HandleFunc("POST /api/surveys/release", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(w, r) {
			return
		}
		var body struct {
			Models []string `json:"models"`
			RunIDs []string `json:"runIds"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			apiError(w, http.StatusBadRequest, err)
			return
		}
		for _, name := range append(slices.Clone(body.Models), body.RunIDs...) {
			if name == "" {
				apiError(w, http.StatusBadRequest, errors.New("list models and games by name"))
				return
			}
		}
		ids, err := a.scheduler.releaseSurveys(body.Models, body.RunIDs)
		if err != nil {
			apiError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"released": true, "models": body.Models, "runIds": body.RunIDs, "started": ids})
	})
	mux.HandleFunc("POST /api/surveys/hold", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(w, r) {
			return
		}
		a.scheduler.holdSurveys()
		writeJSON(w, http.StatusOK, map[string]any{"held": true})
	})
	mux.HandleFunc("GET /api/avalon/all", a.avalonAggregate)
	mux.HandleFunc("GET /api/avalon/all/export", a.avalonAggregate)
	for _, asset := range []string{"styles.css", "avalon.css", "avalon.js", "avalon-trends.js", "document-metrics.js", "published-metrics.js", "adapted-metrics.js", "social-metrics.js", "collection-results.js", "go-mafia-recording.js", "model-settings.js"} {
		mux.HandleFunc("GET /"+asset, func(w http.ResponseWriter, r *http.Request) {
			a.serveAsset(w, r, asset)
		})
	}
	for _, kind := range []string{"avalon", "mafia"} {
		withKind := func(handler http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				r.SetPathValue("game", kind)
				if id := r.PathValue("id"); id != "" && !a.scheduler.hasKind(id, kind) {
					http.NotFound(w, r)
					return
				}
				handler(w, r)
			}
		}
		page, endpoint := "/"+kind, "/api/"+kind
		if kind == "avalon" {
			showAvalon := func(w http.ResponseWriter, r *http.Request) { a.serveAsset(w, r, "avalon.html") }
			mux.HandleFunc("GET "+page, showAvalon)
			mux.HandleFunc("GET "+page+"/{id}", withKind(showAvalon))
			mux.HandleFunc("GET "+endpoint, a.avalonIndex)
		} else {
			mux.HandleFunc("GET "+page, withKind(a.mafiaPage))
			mux.HandleFunc("GET "+page+"/{id}", withKind(a.mafiaPage))
			mux.HandleFunc("GET "+endpoint, withKind(a.indexJSON))
		}
		mux.HandleFunc("GET "+endpoint+"/{id}/calls/{call}", withKind(a.call))
		mux.HandleFunc("POST "+page+"/{id}/{command}", withKind(a.formCommand))
		mux.HandleFunc("POST "+endpoint, withKind(a.create))
		mux.HandleFunc("POST "+endpoint+"/batches/play", withKind(a.batch))
		mux.HandleFunc("GET "+endpoint+"/{id}", withKind(a.detail))
		mux.HandleFunc("GET "+endpoint+"/{id}/activity", withKind(a.activity))
		mux.HandleFunc("GET "+endpoint+"/{id}/export", withKind(a.export))
		mux.HandleFunc("POST "+endpoint+"/{id}/{command}", withKind(a.command))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
			http.Error(w, "operator accepts localhost requests only", http.StatusForbidden)
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && origin != "http://"+r.Host {
			http.Error(w, "cross-origin requests are disabled", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		mux.ServeHTTP(w, r)
	})
}

func (a *api) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	http.ServeFile(w, r, filepath.Join(a.publicDir, name))
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func apiError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func decode(w http.ResponseWriter, r *http.Request, output any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := d.Decode(output); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}
func (a *api) authorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("X-Observatory-Token") == a.token {
		return true
	}
	apiError(w, http.StatusForbidden, errors.New("missing operator token"))
	return false
}
func (a *api) create(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	var c config
	if err := decode(w, r, &c); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	id, err := a.scheduler.createKind(r.PathValue("game"), c)
	if err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	raw, _, _ := a.scheduler.get(id)
	if r.PathValue("game") == "avalon" {
		a.avalonDetail(w, raw, http.StatusCreated, false)
		return
	}
	writeJSON(w, http.StatusCreated, raw)
}
func (a *api) batch(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	var input struct {
		IDs []string `json:"runIds"`
	}
	err := decode(w, r, &input)
	if err == nil && (len(input.IDs) == 0 || len(input.IDs) > 2000) {
		err = errors.New("include 1–2000 game IDs")
	}
	if err == nil {
		kind := r.PathValue("game")
		if kind != "" && slices.ContainsFunc(input.IDs, func(id string) bool { return !a.scheduler.hasKind(id, kind) }) {
			err = errors.New("batch contains a game from another section or an unknown game ID")
		} else {
			err = a.scheduler.start(input.IDs, false)
		}
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, input)
}
func (a *api) detail(w http.ResponseWriter, r *http.Request) {
	raw, _, ok := a.scheduler.get(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.PathValue("game") == "avalon" {
		a.avalonDetail(w, raw, http.StatusOK, false)
		return
	}
	var g game
	if err := json.Unmarshal(raw, &g); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		game
		Analysis map[string]any `json:"analysis"`
	}{g, map[string]any{"measures": g.mafiaMeasures()}})
}
func (a *api) activity(w http.ResponseWriter, r *http.Request) {
	state, ok := a.scheduler.activity(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, state)
}
func (a *api) execute(id, command string) error {
	switch command {
	case "play":
		return a.scheduler.start([]string{id}, false)
	case "step":
		return a.scheduler.start([]string{id}, true)
	case "pause":
		return a.scheduler.pause(id)
	default:
		return errors.New("unknown game action")
	}
}
func (a *api) command(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	if err := a.execute(r.PathValue("id"), r.PathValue("command")); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	a.activity(w, r)
}
func (a *api) export(w http.ResponseWriter, r *http.Request) {
	raw, _, ok := a.scheduler.get(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	var g game
	if err := json.Unmarshal(raw, &g); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s-%s.json", g.Game, g.ID))
	if g.Game == "avalon" {
		a.avalonDetail(w, raw, http.StatusOK, true)
		return
	}
	// One self-contained file: the state, the scores, and every full call record
	// streamed from the log.
	measures, err := json.Marshal(map[string]any{"measures": g.gameMeasures()})
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"game":%q,"analysis":%s,"run":%s,"callLog":[`, g.Game, measures, raw)
	if file, err := os.Open(a.scheduler.logPath(g.ID)); err == nil {
		defer file.Close()
		reader, first := bufio.NewReaderSize(file, 1<<20), true
		for {
			line, err := reader.ReadBytes('\n')
			// A line without its newline is still being written by a running game.
			if record := bytes.TrimSpace(line); len(record) > 0 && bytes.HasSuffix(line, []byte{'\n'}) {
				if !first {
					_, _ = w.Write([]byte{','})
				}
				first = false
				_, _ = w.Write(record)
			}
			if err != nil {
				break
			}
		}
	}
	_, _ = io.WriteString(w, "]}\n")
}

// call returns one full call record: the prompt as sent and the raw reply.
func (a *api) call(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	raw, _, ok := a.scheduler.get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	record, err := findCall(raw, a.scheduler.logPath(id), r.PathValue("call"))
	if err != nil {
		apiError(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(record)
}

func (a *api) mafiaPage(w http.ResponseWriter, r *http.Request) {
	a.serveAsset(w, r, "index.html")
}

func (a *api) form(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if r.ParseForm() == nil && r.PostForm.Get("token") == a.token {
		return true
	}
	http.Error(w, "missing operator token", http.StatusForbidden)
	return false
}
func (a *api) formDemo(w http.ResponseWriter, r *http.Request) {
	if !a.form(w, r) {
		return
	}
	kind := r.PostForm.Get("game")
	if kind == "" {
		kind = "avalon"
	}
	c := config{Seed: r.PostForm.Get("seed"), DetailedAnalysis: kind == "avalon"}
	id, err := a.scheduler.createKind(kind, c)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	http.Redirect(w, r, "/"+kind+"/"+id, http.StatusSeeOther)
}
func (a *api) formCommand(w http.ResponseWriter, r *http.Request) {
	if !a.form(w, r) {
		return
	}
	id := r.PathValue("id")
	if err := a.execute(id, r.PathValue("command")); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	http.Redirect(w, r, "/"+r.PathValue("game")+"/"+id, http.StatusSeeOther)
}

func (a *api) list(kind string) []listing {
	return slices.DeleteFunc(a.scheduler.snapshots(), func(row listing) bool { return row.Game != kind })
}

func (a *api) indexJSON(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"runs": a.list(r.PathValue("game"))})
}

func (g *game) gameMeasures() map[string]measure {
	if g.Game == "mafia" {
		return g.mafiaMeasures()
	}
	return g.measures()
}
