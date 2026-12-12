// Package secrets defines the secret Store plugin interface: where the
// secrets that configuration names are kept (ADR 0038, DESIGN §23).
package secrets

import (
	"context"
	"errors"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Info describes a store.
type Info struct {
	Name string `json:"name"`
}

// Secret is one value read from a store.
type Secret struct {
	Value string
	// Version changes when the value changes, if the store tracks
	// versions; empty otherwise.
	Version string
	// ExpiresAt ends a lease (a dynamic secret); zero when the value does
	// not expire.
	ExpiresAt time.Time
}

// Errors.
var (
	// ErrNotFound is a path, or a key in it, that does not exist.
	ErrNotFound = errors.New("secrets: not found")
	// ErrForbidden is a read the store refused.
	ErrForbidden = errors.New("secrets: forbidden")
)

// Store reads secrets.
type Store interface {
	Info() Info
	// Get reads the secret at path. key picks one field of a secret that
	// holds several; "" asks for the secret's whole value, which a store
	// whose secrets are sets of fields only has for a set of one.
	Get(ctx context.Context, path, key string) (Secret, error)
}

// Builtins is the registry of builtin stores. Stores are built with the
// process environment only: their own credentials cannot come from
// another store.
var Builtins = plugin.NewRegistry[Store]("secrets")
