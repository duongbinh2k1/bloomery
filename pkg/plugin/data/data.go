// Package data defines the DataProvider plugin interface (DESIGN §14):
// test data a sandbox's commands can reach, provisioned per task and gone
// with the sandbox. Production data never enters a sandbox.
package data

import (
	"context"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Info describes a provider.
type Info struct {
	Name string `json:"name"`
	Mode string `json:"mode"` // none | seed | branch | sharedReadOnly
}

// Plan is a JobSpec's dataPlan section.
type Plan struct {
	Name string    `json:"name"`
	Mode string    `json:"mode"`
	Seed *SeedPlan `json:"seed,omitempty"`
}

// SeedPlan is the `seed` mode: a database image loaded with fixtures.
type SeedPlan struct {
	Image string `json:"image"`
	// Fixtures are workspace paths (SQL or dumps the image's init
	// directory understands), loaded in order.
	Fixtures []string          `json:"fixtures,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	// Port the database listens on; guessed from well-known images when 0.
	Port int `json:"port,omitempty"`
}

// Handle is a provisioned data source.
type Handle struct {
	ID string
	// Env is added to every command in the sandbox: connection details
	// (BLOOMERY_DATA_HOST, BLOOMERY_DATA_PORT and the plan's env).
	Env map[string]string
}

// Provider provisions sandbox data.
type Provider interface {
	Info() Info
	// Provision makes the plan's data reachable from sb and returns once it
	// is ready.
	Provision(ctx context.Context, plan Plan, sb sandbox.Sandbox) (Handle, error)
	// Release removes the data early; destroying the sandbox also does.
	Release(ctx context.Context, sb sandbox.Sandbox, h Handle) error
}

// Builtins is the registry of builtin data providers, keyed by mode.
var Builtins = plugin.NewRegistry[Provider]("data")
