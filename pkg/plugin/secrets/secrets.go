// Package secrets defines the secret Store plugin interface: where the
// secrets that configuration names are kept (ADR 0038, DESIGN §23).
package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// JSONField returns the string value of key in raw, a JSON object: how
// stores whose secrets are one opaque value (a file, an AWS or GCP
// secret) serve a key. A missing key wraps ErrNotFound. Errors never
// quote raw, which is a secret.
func JSONField(raw []byte, key string) (string, error) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", fmt.Errorf("key %q needs a JSON object in the secret", key)
	}
	v, ok := fields[key]
	if !ok {
		return "", fmt.Errorf("no key %q: %w", key, ErrNotFound)
	}
	str, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("key %q is not a string", key)
	}
	return str, nil
}
