// Package plugin holds what every plugin interface shares: configuration and
// the builtin registry (DESIGN §23).
package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
)

// APIVersion is the version of every interface under pkg/plugin (DESIGN §23.5).
const APIVersion = "v1alpha1"

// Config is a plugin's free-form configuration, as written in server.yaml or
// runner.yaml under `config:`.
type Config map[string]any

// Decode converts c into a typed struct through JSON. Unknown keys are an
// error so typos in configuration surface early.
func (c Config) Decode(out any) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("plugin config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("plugin config: %w", err)
	}
	return nil
}

// Factory builds a plugin instance from its configuration. Building may
// read secrets through host (ADR 0038).
type Factory[T any] func(ctx context.Context, cfg Config, host Host) (T, error)

// Registry maps names to factories for one interface. Builtin plugins
// register themselves in init(); this is the one stateful global the
// project allows.
type Registry[T any] struct {
	kind string
	mu   sync.RWMutex
	m    map[string]Factory[T]
}

// NewRegistry returns an empty registry for the named interface.
func NewRegistry[T any](kind string) *Registry[T] {
	return &Registry[T]{kind: kind, m: map[string]Factory[T]{}}
}

// Register adds a factory. Registering a name twice panics: it is a
// programming error caught at start-up.
func (r *Registry[T]) Register(name string, f Factory[T]) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == "" || f == nil {
		panic(fmt.Sprintf("plugin: invalid %s registration %q", r.kind, name))
	}
	if _, dup := r.m[name]; dup {
		panic(fmt.Sprintf("plugin: %s %q registered twice", r.kind, name))
	}
	r.m[name] = f
}

// New builds the named plugin.
func (r *Registry[T]) New(ctx context.Context, name string, cfg Config, host Host) (T, error) {
	r.mu.RLock()
	f, ok := r.m[name]
	r.mu.RUnlock()
	if !ok {
		var zero T
		return zero, fmt.Errorf("unknown %s plugin %q (have %v)", r.kind, name, r.Names())
	}
	p, err := f(ctx, cfg, host)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%s plugin %q: %w", r.kind, name, err)
	}
	return p, nil
}

// Names lists registered plugins, sorted.
func (r *Registry[T]) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for n := range r.m {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}
