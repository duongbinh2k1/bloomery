// Package action defines the Action plugin interface: what an `action` node
// calls on the server (DESIGN §8.2, §23).
package action

import (
	"context"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Info describes an action.
type Info struct {
	Name string `json:"name"`
}

// Request is one invocation. The host fills in the run context.
type Request struct {
	RunID   string
	NodeKey string
	Visit   int
	// With holds the node's rendered `with:` arguments.
	With map[string]any
	// Repo, RunBranch and DefaultBranch describe the run's repository.
	Repo          scm.RepoRef
	RunBranch     string
	DefaultBranch string
	// SCM is the provider for Repo.
	SCM scm.Provider
	// IdempotencyKey is stable across retries of the same task; actions
	// that create things must pass it on.
	IdempotencyKey string
}

// Result becomes the node's outputs.
type Result struct {
	Outputs map[string]any
}

// Action does one thing on the server's behalf. Returned errors fail the
// node; an action must be safe to call again with the same idempotency key.
type Action interface {
	Info() Info
	Execute(ctx context.Context, req Request) (Result, error)
}

// Builtins is the registry of builtin actions.
var Builtins = plugin.NewRegistry[Action]("action")
