// Package gateway defines the model Gateway plugin interface (DESIGN §16.1).
//
// The server issues one virtual key per task lease, capped at the budget the
// node still has, reads the key's usage back when the task completes, and
// again once the gateway's UsageDelay has passed (ADR 0066).
package gateway

import (
	"context"
	"errors"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Info describes a gateway.
type Info struct {
	Name string `json:"name"`
	// AuthoritativeUsage is true when Usage reports what the model provider
	// billed; the server then prefers it over the harness's own figure.
	AuthoritativeUsage bool `json:"authoritativeUsage"`
	// UsageDelay is how long after a request a key's Usage may still
	// change, for gateways that record spend in batches; zero means Usage
	// is final at once (ADR 0066).
	UsageDelay time.Duration `json:"usageDelay,omitempty"`
}

// KeyRequest asks for a virtual key for one task lease.
type KeyRequest struct {
	TaskID string
	RunID  string
	// MaxBudgetUSD is the hard spending cap; zero or less means uncapped.
	MaxBudgetUSD float64
	// Models the key may call; empty means any the gateway allows.
	Models []string
	TTL    time.Duration
}

// Key is an issued virtual key. Value is the secret the harness sends; ID
// identifies the key for Usage and RevokeKey and is safe to store and log.
// A gateway that issues nothing (passthrough) returns the zero Key.
type Key struct {
	ID    string
	Value string
	// BaseURL is the model endpoint the sandbox calls with Value.
	BaseURL   string
	ExpiresAt time.Time
	// Providers are the providers the gateway routes the key's model to
	// (KeyRequest.Models with one model), sorted; empty when it does not
	// know or the key is for several models (ADR 0049).
	Providers []string
}

// Usage is what a key has spent.
type Usage struct {
	SpendUSD     float64 `json:"spendUsd"`
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
}

// ErrUnknownKey is returned by Usage for a key the gateway never issued,
// and may be by RevokeKey for one it no longer holds.
var ErrUnknownKey = errors.New("gateway: unknown key")

// Gateway issues and accounts virtual keys.
type Gateway interface {
	Info() Info
	IssueKey(ctx context.Context, req KeyRequest) (Key, error)
	// Usage reports what the key spent, after it was revoked too: spend
	// can arrive up to Info().UsageDelay late (ADR 0066).
	Usage(ctx context.Context, keyID string) (Usage, error)
	// RevokeKey is idempotent: revoking a revoked key succeeds.
	RevokeKey(ctx context.Context, keyID string) error
}

// Builtins is the registry of builtin gateways.
var Builtins = plugin.NewRegistry[Gateway]("gateway")
