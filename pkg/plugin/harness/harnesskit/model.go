package harnesskit

import (
	"errors"
	"fmt"
)

// Model is what a harness's configuration says about a model the gateway
// serves under a name the agent CLI does not know: its limits and prices.
type Model struct {
	// ContextWindow and MaxOutputTokens are in tokens; 0 leaves them to the
	// CLI.
	ContextWindow   int64 `json:"contextWindow,omitempty"`
	MaxOutputTokens int64 `json:"maxOutputTokens,omitempty"`
	// Pricing is used to report a cost the CLI does not.
	Pricing *Pricing `json:"pricing,omitempty"`
}

// Pricing is USD per million tokens.
type Pricing struct {
	Input       float64 `json:"input"`
	CachedInput float64 `json:"cachedInput,omitempty"`
	Output      float64 `json:"output"`
}

// Validate refuses negative values.
func (m Model) Validate() error {
	if m.ContextWindow < 0 || m.MaxOutputTokens < 0 {
		return errors.New("token limits must not be negative")
	}
	if p := m.Pricing; p != nil && (p.Input < 0 || p.CachedInput < 0 || p.Output < 0) {
		return fmt.Errorf("prices must not be negative")
	}
	return nil
}

// Cost is the price of a call: input counts every input token, cached
// the part of them read from the cache.
func (p Pricing) Cost(input, cached, output int64) float64 {
	cached = min(max(cached, 0), max(input, 0))
	return (float64(input-cached)*p.Input + float64(cached)*p.CachedInput + float64(output)*p.Output) / 1e6
}
