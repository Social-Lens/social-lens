package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type connection struct {
	ReasoningLevel      string         `json:"reasoningLevel,omitempty"`
	SupportsTemperature *bool          `json:"supportsTemperature,omitempty"`
	Provider            string         `json:"provider"`
	Mode                string         `json:"mode"`
	Model               string         `json:"model"`
	Temperature         *float64       `json:"temperature,omitempty"`
	MaxOutputTokens     int            `json:"maxOutputTokens,omitempty"`
	Reasoning           map[string]any `json:"reasoning,omitempty"`
	// Server picks one of the provider's servers when it lists several. It is
	// set when the game is created, and every seat of one provider in a game
	// shares it, so the game's prompts reuse that server's prefix cache.
	Server int `json:"server,omitempty"`
}

type endpoint struct {
	OutputTokenParameter string            `json:"outputTokenParameter"`
	APIKeyEnv            string            `json:"apiKeyEnv"`
	Headers              map[string]string `json:"headers"`
	ReasoningLevel       string            `json:"reasoningLevel"`
	ReasoningParameter   string            `json:"reasoningParameter"`
	SupportsTemperature  *bool             `json:"supportsTemperature"`

	Provider         string         `json:"provider"`
	Model            string         `json:"model"`
	BaseURL          string         `json:"baseUrl"`
	BaseURLs         []string       `json:"baseUrls"` // several servers of the same model, each its own backend
	MaxOutputTokens  int            `json:"maxOutputTokens"`
	Concurrency      int            `json:"concurrency"` // requests to keep in flight (the dispatcher's fill)
	Burst            *int           `json:"burst"`       // extra slots for gameplay only
	TimeoutMS        int            `json:"timeoutMs"`
	Temperature      *float64       `json:"temperature"`
	StructuredOutput *bool          `json:"structuredOutput"`
	ExtraBody        map[string]any `json:"extraBody"`

	backends []string // dispatcher name of each server in BaseURLs
}

type modelResponse struct {
	ID       string         `json:"id"`
	Model    string         `json:"model"`
	Provider string         `json:"provider"`
	Usage    map[string]any `json:"usage"`
	Choices  []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error   json.RawMessage `json:"error"`
	retries int
	batch   string // the OpenRouter batch that answered the request, if any
}

var errIncompleteOutput = errors.New("no complete answer")

// A request that fails for a passing reason is sent again after each of these
// waits, about 8.7 minutes in all, so a provider outage of a few minutes does not
// pause the game. A server's Retry-After can lengthen a wait up to maxRetryAfter.
var retryWaits = []time.Duration{2 * time.Second, 8 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

const maxRetryAfter = 10 * time.Minute

// failure says whether a failed exchange is worth sending again.
type failure struct {
	passing    bool          // a refused or dropped connection, a cut-off reply, or HTTP 408, 429 or 5xx
	timeout    bool          // the request ran out of time; it is sent again only once
	retryAfter time.Duration // the server's Retry-After, if it sent one
}

// retryAfter reads a Retry-After header given in seconds or as an HTTP date.
func retryAfter(h http.Header, now time.Time) time.Duration {
	value := strings.TrimSpace(h.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

type generators struct {
	client    *http.Client
	local     map[string]endpoint
	apiKey    string
	routerURL string
	limit     int // default requests in flight per backend
	burst     int // default extra gameplay slots per backend
	dispatch  *dispatcher
	batches   *batcher // set when OpenRouter surveys go through the Batch API

	mu   sync.Mutex
	next map[string]int // the server the next new game of each provider uses
}

func newGenerators(file string, limit int) (*generators, error) {
	g := &generators{client: &http.Client{}, apiKey: os.Getenv("OPENROUTER_API_KEY"), routerURL: "https://openrouter.ai/api/v1",
		limit: limit, burst: 4, dispatch: newDispatcher(), local: make(map[string]endpoint)}
	if url := os.Getenv("OPENROUTER_BASE_URL"); url != "" {
		g.routerURL = url
	}
	if file == "" {
		return g, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var config struct{ Servers []endpoint }
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	for _, e := range config.Servers {
		if e.BaseURL != "" && len(e.BaseURLs) > 0 {
			return nil, fmt.Errorf("set baseUrl or baseUrls for %s, not both", e.Provider)
		}
		if e.BaseURL != "" {
			e.BaseURLs = []string{e.BaseURL}
		}
		if e.Provider == "" || e.Provider == "openrouter" || e.Model == "" || len(e.BaseURLs) == 0 || g.local[e.Provider].Provider != "" {
			return nil, errors.New("invalid or duplicate local provider")
		}
		for _, raw := range e.BaseURLs {
			address, err := url.Parse(raw)
			if err != nil || address.Host == "" || (address.Scheme != "http" && address.Scheme != "https") || address.User != nil {
				return nil, fmt.Errorf("invalid endpoint URL for %s", e.Provider)
			}
			if e.APIKeyEnv != "" && address.Scheme != "https" && address.Hostname() != "127.0.0.1" && address.Hostname() != "localhost" && address.Hostname() != "::1" {
				return nil, fmt.Errorf("authenticated endpoint %s requires HTTPS", e.Provider)
			}
			name := e.Provider + "@" + address.Host + strings.TrimRight(address.Path, "/")
			if slices.Contains(e.backends, name) {
				return nil, fmt.Errorf("%s lists %s twice", e.Provider, raw)
			}
			e.backends = append(e.backends, name)
		}
		e.BaseURL = e.BaseURLs[0]
		if len(e.BaseURLs) == 1 {
			e.backends = []string{e.Provider}
		}
		if e.OutputTokenParameter != "" && e.OutputTokenParameter != "max_completion_tokens" {
			return nil, fmt.Errorf("invalid outputTokenParameter for %s", e.Provider)
		}
		switch e.ReasoningParameter {
		case "", "chat_template_kwargs", "reasoning_effort", "reasoning":
		default:
			return nil, fmt.Errorf("invalid reasoningParameter for %s", e.Provider)
		}
		g.local[e.Provider] = e
	}
	return g, nil
}

// resolve checks a connection and returns its endpoint and its backend name.
func (g *generators) resolve(c connection) (endpoint, string, bool, error) {
	e, local := g.local[c.Provider]
	if !local && c.Provider != "openrouter" {
		return e, "", false, fmt.Errorf("provider %q is unavailable in the Go runner", c.Provider)
	}
	if c.Mode != "" && c.Mode != "api" {
		return e, "", false, errors.New("the Go runner requires an API connection")
	}
	if c.Model == "" || (local && c.Model != e.Model) {
		return e, "", false, fmt.Errorf("invalid model for %s", c.Provider)
	}
	if c.Server < 0 {
		return e, "", false, fmt.Errorf("invalid server for %s", c.Provider)
	}
	key := c.Provider
	if local && len(e.BaseURLs) > 1 {
		// A game saved with more servers than the manifest now lists wraps around.
		i := c.Server % len(e.BaseURLs)
		e.BaseURL, key = e.BaseURLs[i], e.backends[i]
	}
	if !local {
		if g.apiKey == "" {
			return e, "", false, errors.New("OPENROUTER_API_KEY is required")
		}
		e.BaseURL, e.TimeoutMS = g.routerURL, 480000
		settings := benchmarkModels[c.Model]
		e.MaxOutputTokens = 4096
		switch c.Model {
		case "openai/gpt-5-nano", "openai/gpt-6-luna", "anthropic/claude-haiku-5.5", "z-ai/glm-5.3", "google/gemini-3.8-flash":
			e.MaxOutputTokens = 16384
		case "deepseek/deepseek-v4.1-flash-1017":
			e.MaxOutputTokens = 32768
		}
		if settings.Unstructured {
			structured := false
			e.StructuredOutput = &structured
		}
		key += "/" + c.Model
	}
	if e.APIKeyEnv != "" && os.Getenv(e.APIKeyEnv) == "" {
		return e, "", local, fmt.Errorf("%s is required for %s", e.APIKeyEnv, c.Provider)
	}
	if e.TimeoutMS <= 0 {
		e.TimeoutMS = 180000
	}
	return e, key, local, nil
}

// pinServer chooses the server a new game uses for a provider, taking the
// provider's servers in turn. A provider with one server always gets 0.
func (g *generators) pinServer(provider string) int {
	n := len(g.local[provider].BaseURLs)
	if n < 2 {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.next == nil {
		g.next = make(map[string]int)
	}
	i := g.next[provider] % n
	g.next[provider] = i + 1
	return i
}

// acquire waits for a request slot on the connection's backend. Gameplay is
// admitted ahead of surveys. The caller frees the slot with the returned function.
func (g *generators) acquire(ctx context.Context, class requestClass, c connection) (func(), error) {
	e, key, _, err := g.resolve(c)
	if err != nil {
		return nil, err
	}
	fill, burst := e.Concurrency, g.burst
	if fill < 1 {
		fill = g.limit
	}
	if e.Burst != nil {
		burst = *e.Burst
	}
	return g.dispatch.acquire(ctx, key, fill, burst, class)
}

// generate waits for a slot, sends one request and frees the slot.
func (g *generators) generate(ctx context.Context, class requestClass, c connection, prompt string, schema map[string]any) (modelResponse, error) {
	release, err := g.acquire(ctx, class, c)
	if err != nil {
		return modelResponse{}, err
	}
	defer release()
	return g.send(ctx, c, prompt, schema)
}

// send posts a request whose slot the caller holds. It tries again after a
// refused connection, a cut-off reply, or an HTTP 408, 429 or 5xx, and once after
// a timeout.
func (g *generators) send(ctx context.Context, c connection, prompt string, schema map[string]any) (modelResponse, error) {
	body, e, key, local, err := g.request(c, prompt, schema)
	if err != nil {
		return modelResponse{}, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return modelResponse{}, err
	}
	var result modelResponse
	timeouts := 0
	for attempt := 0; ; attempt++ {
		var f failure
		result, f, err = g.post(ctx, c, e, local, raw)
		result.retries = attempt
		retry := f.passing || (f.timeout && timeouts == 0)
		if f.timeout {
			timeouts++
		}
		if err == nil || !retry || attempt == len(retryWaits) {
			break
		}
		select {
		case <-time.After(max(retryWaits[attempt], min(f.retryAfter, maxRetryAfter))):
		case <-ctx.Done():
			g.dispatch.note(key, attempt, true)
			return result, ctx.Err()
		}
	}
	g.dispatch.note(key, result.retries, err != nil && !errors.Is(err, errIncompleteOutput))
	return result, err
}

// request builds the chat-completions body for one prompt, as sent to the
// connection's endpoint, and names the dispatcher backend it belongs to.
func (g *generators) request(c connection, prompt string, schema map[string]any) (map[string]any, endpoint, string, bool, error) {
	e, key, local, err := g.resolve(c)
	if err != nil {
		return nil, e, "", false, err
	}
	body := make(map[string]any)
	for key, value := range e.ExtraBody {
		body[key] = value
	}
	body["model"] = c.Model
	body["stream"] = false
	body["messages"] = []map[string]string{{"role": "user", "content": prompt}}
	budget := c.MaxOutputTokens
	if budget <= 0 {
		budget = e.MaxOutputTokens
	}
	if budget <= 0 {
		budget = 4096
	}
	outputParameter := e.OutputTokenParameter
	if outputParameter == "" {
		outputParameter = "max_tokens"
	}
	body[outputParameter] = budget
	if c.SupportsTemperature == nil || *c.SupportsTemperature {
		if c.Temperature != nil {
			body["temperature"] = *c.Temperature
		} else if e.Temperature != nil && c.SupportsTemperature == nil {
			body["temperature"] = *e.Temperature
		} else if c.SupportsTemperature == nil && !local && c.Model != "openai/gpt-5-nano" && c.Model != "openai/gpt-6-luna" && c.Model != "anthropic/claude-haiku-5.5" {
			body["temperature"] = 0
		}
	} else {
		delete(body, "temperature")
	}
	level := c.reasoningLevel()
	if !local {
		if c.Reasoning != nil {
			body["reasoning"] = c.Reasoning
		} else if level != "default" {
			body["reasoning"] = map[string]any{"effort": level}
		}
	} else {
		if c.ReasoningLevel != "" {
			kwargs, _ := body["chat_template_kwargs"].(map[string]any)
			if kwargs != nil {
				kwargs = maps.Clone(kwargs)
				delete(kwargs, "reasoning_effort")
				if len(kwargs) == 0 {
					delete(body, "chat_template_kwargs")
				} else {
					body["chat_template_kwargs"] = kwargs
				}
			}
		}
		if level != "default" && level != "custom" {
			switch e.ReasoningParameter {
			case "reasoning_effort":
				body["reasoning_effort"] = level
			case "reasoning":
				body["reasoning"] = map[string]any{"effort": level}
			default:
				kwargs, _ := body["chat_template_kwargs"].(map[string]any)
				kwargs = maps.Clone(kwargs)
				if kwargs == nil {
					kwargs = make(map[string]any)
				}
				kwargs["reasoning_effort"] = level
				body["chat_template_kwargs"] = kwargs
			}
		} else if level == "custom" && c.Reasoning != nil {
			body["reasoning"] = c.Reasoning
		}
	}
	if schema != nil && (e.StructuredOutput == nil || *e.StructuredOutput) {
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "research_output", "strict": true, "schema": schema}}
	}
	if !local {
		body["provider"] = map[string]bool{"require_parameters": true, "allow_fallbacks": false}
	}
	return body, e, key, local, nil
}

// complete reports a reply without a finished answer, which may be asked again.
func complete(result modelResponse, provider string) error {
	if len(result.Choices) == 0 || strings.TrimSpace(result.Choices[0].Message.Content) == "" || result.Choices[0].FinishReason == "length" {
		return fmt.Errorf("%s: %w", provider, errIncompleteOutput)
	}
	return nil
}

// post makes one HTTP exchange. The failure says whether the request is worth
// sending again.
func (g *generators) post(parent context.Context, c connection, e endpoint, local bool, raw []byte) (modelResponse, failure, error) {
	var result modelResponse
	ctx, cancel := context.WithTimeout(parent, time.Duration(e.TimeoutMS)*time.Millisecond)
	defer cancel()
	// A paused game is final. A request that ran out of its own time may pass.
	cut := func() failure {
		return failure{timeout: parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded)}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.BaseURL, "/")+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return result, failure{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for header, value := range e.Headers {
		req.Header.Set(header, value)
	}
	if !local {
		req.Header.Set("Authorization", "Bearer "+g.apiKey)
	} else if key := os.Getenv(e.APIKeyEnv); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := g.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result, cut(), fmt.Errorf("%s request failed: %w", c.Provider, err)
		}
		// A refused or dropped connection may pass.
		return result, failure{passing: true}, fmt.Errorf("%s request failed: %w", c.Provider, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		passing := res.StatusCode == http.StatusRequestTimeout || res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
		return result, failure{passing: passing, retryAfter: retryAfter(res.Header, time.Now())}, fmt.Errorf("%s HTTP %d", c.Provider, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&result); err != nil {
		if ctx.Err() != nil {
			return result, cut(), fmt.Errorf("%s response interrupted: %w", c.Provider, ctx.Err())
		}
		var field *json.UnmarshalTypeError
		if errors.As(err, &field) {
			return result, failure{}, fmt.Errorf("%s returned an unexpected response type for %s", c.Provider, field.Field)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return result, failure{passing: true}, fmt.Errorf("%s response ended before a complete JSON object: %w", c.Provider, err)
		}
		return result, failure{}, fmt.Errorf("%s returned invalid JSON", c.Provider)
	}
	return result, failure{}, complete(result, c.Provider)
}

// Redact configured credentials from stored model output.
func (g *generators) redact(c connection, value string) string {
	key := g.apiKey
	if c.Provider != "openrouter" {
		e := g.local[c.Provider]
		key = os.Getenv(e.APIKeyEnv)
	}
	if key != "" {
		return strings.ReplaceAll(value, key, "[redacted]")
	}
	return value
}
