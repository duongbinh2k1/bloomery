// Package gateway defines the model Gateway plugin interface (DESIGN §16.1).
//
// The server issues one virtual key per task lease, capped at the budget the
// node still has, and reads the key's usage back when the task completes.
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

// ErrUnknownKey is returned by Usage and RevokeKey for a key the gateway
// does not know (never issued, or already deleted).
var ErrUnknownKey = errors.New("gateway: unknown key")

// Gateway issues and accounts virtual keys.
type Gateway interface {
	Info() Info
	IssueKey(ctx context.Context, req KeyRequest) (Key, error)
	Usage(ctx context.Context, keyID string) (Usage, error)
	// RevokeKey is idempotent: revoking a revoked key succeeds.
	RevokeKey(ctx context.Context, keyID string) error
}

// Builtins is the registry of builtin gateways.
var Builtins = plugin.NewRegistry[Gateway]("gateway")
