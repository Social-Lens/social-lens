package main

import (
	"fmt"
	"strings"
)

type modelSettings struct {
	ReasoningLevel      string `json:"reasoningLevel"`
	MaxOutputTokens     int    `json:"maxOutputTokens"`
	SupportsTemperature bool   `json:"supportsTemperature"`
	Unstructured        bool   `json:"-"`
}

var benchmarkModels = map[string]modelSettings{
	"openai/gpt-6.1-terra":                  {"low", 32768, false, false},
	"anthropic/claude-haiku-5.5":            {"high", 32768, false, false},
	"x-ai/grok-4.7":                         {"low", 32768, true, false},
	"google/gemini-3.8-flash":               {"default", 32768, true, false},
	"thinkingmachines/inkling-2-small:free": {"default", 32768, true, true},
	"thinkingmachines/inkling-2-small":      {"default", 32768, true, false}, // paid route: structured output, no free-tier limit
	"xiaomi/mimo-v2.6-pro":                  {"default", 32768, true, false},
	"minimax/minimax-m3.1-flash":            {"default", 32768, true, false},
	"deepseek/deepseek-v4.1-flash-1017":     {"high", 65536, true, false},
	"openai/gpt-6-luna":                     {"max", 65536, false, false},
	"z-ai/glm-5.3-flash":                    {"default", 32768, true, false},
	"z-ai/glm-5.3":                          {"default", 32768, true, false},
	"xiaomi/mimo-v2.6-flash":                {"default", 32768, true, false},
	"mistralai/mistral-large-4-0":           {"high", 32768, true, false},
	"meta/muse-spark-open":                  {"xhigh", 65536, true, false},
	"openai/gpt-5-nano":                     {"default", 16384, false, false},
	"openai/gpt-4.1-nano":                   {"default", 4096, true, false},
	"anthropic/claude-haiku-4.5":            {"default", 16384, true, false},
	"google/gemini-2.5-flash-lite":          {"default", 16384, true, false},
}

func (c connection) reasoningLevel() string {
	if c.ReasoningLevel != "" {
		return c.ReasoningLevel
	}
	if effort, ok := c.Reasoning["effort"].(string); ok && effort != "" {
		return effort
	}
	if c.Reasoning != nil {
		return "custom"
	}
	return "default"
}

// Freeze defaults on creation. Existing recordings continue to send the
// settings they already carry, and never acquire a new benchmark effort.
func (g *generators) configure(c connection) (connection, error) {
	settings := benchmarkModels[c.Model]
	if endpoint, ok := g.local[c.Provider]; ok {
		settings = endpoint.settings()
	}
	if c.ReasoningLevel == "" {
		c.ReasoningLevel = c.reasoningLevel()
		if c.Reasoning == nil && settings.ReasoningLevel != "" {
			c.ReasoningLevel = settings.ReasoningLevel
		}
	}
	switch c.ReasoningLevel {
	case "default", "none", "minimal", "low", "medium", "high", "xhigh", "max", "custom":
	default:
		return c, fmt.Errorf("invalid reasoning level %q", c.ReasoningLevel)
	}
	if effort, ok := c.Reasoning["effort"].(string); ok && effort != c.ReasoningLevel {
		return c, fmt.Errorf("reasoning effort and reasoning level disagree for %s", c.Model)
	}
	if c.MaxOutputTokens == 0 {
		c.MaxOutputTokens = settings.MaxOutputTokens
		if c.MaxOutputTokens == 0 {
			c.MaxOutputTokens = 4096
		}
	}
	if c.MaxOutputTokens < 1 {
		return c, fmt.Errorf("output cap must be positive for %s", c.Model)
	}
	if c.SupportsTemperature == nil {
		c.SupportsTemperature = &settings.SupportsTemperature
	}
	if endpoint, ok := g.local[c.Provider]; ok && c.Temperature == nil {
		c.Temperature = endpoint.Temperature
	}
	if c.Temperature != nil && !*c.SupportsTemperature {
		return c, fmt.Errorf("%s is not configured to accept temperature", c.Model)
	}
	return c, nil
}

func (e endpoint) settings() modelSettings {
	result := modelSettings{ReasoningLevel: e.ReasoningLevel, MaxOutputTokens: e.MaxOutputTokens, SupportsTemperature: e.Temperature != nil}
	if result.ReasoningLevel == "" {
		result.ReasoningLevel = "default"
		if kwargs, ok := e.ExtraBody["chat_template_kwargs"].(map[string]any); ok {
			if value, ok := kwargs["reasoning_effort"].(string); ok && strings.TrimSpace(value) != "" {
				result.ReasoningLevel = value
			}
		}
	}
	if e.SupportsTemperature != nil {
		result.SupportsTemperature = *e.SupportsTemperature
	}
	return result
}
