// Package secrets resolves the secret names configuration uses (`tokenEnv:
// GITHUB_TOKEN`) to values: from the store the operator mapped a name to,
// else from the process environment (ADR 0038). Server and runner share it.
package secrets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

// Defaults.
const (
	DefaultRefresh  = 5 * time.Minute
	DefaultMaxStale = time.Hour
	// leaseMargin is how long before a lease ends a value is read again.
	leaseMargin = time.Minute
	// retryAfter spaces reads of a value whose last read failed.
	retryAfter  = 10 * time.Second
	readTimeout = 15 * time.Second
)

// Config is the `secrets:` block of server.yaml and runner.yaml.
type Config struct {
	// Refresh is how long a value is used before it is read again.
	Refresh time.Duration `yaml:"refresh"`
	// MaxStale is how long a value without a lease is still used while
	// its store fails.
	MaxStale time.Duration `yaml:"maxStale"`
	// Stores are secret store plugins by name.
	Stores map[string]StoreConfig `yaml:"stores"`
	// Values maps secret names to where they are kept.
	Values map[string]Ref `yaml:"values"`
}

// StoreConfig builds one store.
type StoreConfig struct {
	Plugin string         `yaml:"plugin"`
	Config map[string]any `yaml:"config"`
}

// Ref is where a secret is kept.
type Ref struct {
	Store string `yaml:"store"`
	Path  string `yaml:"path"`
	// Key picks one field of a secret holding several.
	Key string `yaml:"key"`
}

var namePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Resolver implements plugin.Secrets.
type Resolver struct {
	stores   map[string]secrets.Store
	refs     map[string]Ref
	refresh  time.Duration
	maxStale time.Duration
	now      func() time.Time
	log      *slog.Logger

	mu      sync.Mutex
	entries map[string]*entry
}

// entry caches one name. Its mutex makes concurrent callers share a read.
type entry struct {
	mu      sync.Mutex
	value   string
	version string
	fetched time.Time // last successful read
	expires time.Time // lease end; zero without one
	retryAt time.Time // after a failed read, the next read waits until then
	lastErr error
}

// New checks cfg, builds its stores from the process environment and
// reads every mapped value once: a value that cannot be read stops the
// process at start-up rather than at first use.
func New(ctx context.Context, cfg Config, log *slog.Logger) (*Resolver, error) {
	return newResolver(ctx, cfg, log, time.Now)
}

func newResolver(ctx context.Context, cfg Config, log *slog.Logger, now func() time.Time) (*Resolver, error) {
	r := &Resolver{stores: map[string]secrets.Store{}, refs: maps.Clone(cfg.Values), refresh: cfg.Refresh,
		maxStale: cfg.MaxStale, now: now, log: log, entries: map[string]*entry{}}
	if r.refs == nil {
		r.refs = map[string]Ref{}
	}
	if r.refresh == 0 {
		r.refresh = DefaultRefresh
	}
	if r.maxStale == 0 {
		r.maxStale = DefaultMaxStale
	}
	if r.refresh < time.Second || r.maxStale < 0 {
		return nil, fmt.Errorf("secrets: refresh must be at least 1s and maxStale not negative")
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Stores)) {
		sc := cfg.Stores[name]
		st, err := secrets.Builtins.New(ctx, sc.Plugin, plugin.Config(sc.Config), plugin.Host{})
		if err != nil {
			return nil, fmt.Errorf("secrets: store %s: %w", name, err)
		}
		r.stores[name] = st
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(r.refs)) {
		ref := r.refs[name]
		switch {
		case !namePattern.MatchString(name):
			errs = append(errs, fmt.Errorf("secrets: %q is not a secret name (letters, digits and _)", name))
		case r.stores[ref.Store] == nil:
			errs = append(errs, fmt.Errorf("secrets: %s: no store %q", name, ref.Store))
		case ref.Path == "":
			errs = append(errs, fmt.Errorf("secrets: %s: path is required", name))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	for _, name := range slices.Sorted(maps.Keys(r.refs)) {
		if _, err := r.Secret(ctx, name); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return r, nil
}

// Host is what plugins built in this process get.
func (r *Resolver) Host() plugin.Host { return plugin.Host{Secrets: r} }

// Secret implements plugin.Secrets.
func (r *Resolver) Secret(ctx context.Context, name string) (string, error) {
	ref, ok := r.refs[name]
	if !ok {
		return plugin.EnvSecrets{}.Secret(ctx, name)
	}
	e := r.entry(name)
	e.mu.Lock()
	defer e.mu.Unlock()
	now := r.now()
	if e.value != "" && r.fresh(e, now) {
		return e.value, nil
	}
	if !e.retryAt.IsZero() && now.Before(e.retryAt) {
		return r.fallback(name, e, now)
	}
	s, err := r.read(ctx, name, ref)
	if err != nil {
		e.lastErr, e.retryAt = err, now.Add(retryAfter)
		return r.fallback(name, e, now)
	}
	if e.value != "" && s.Value != e.value {
		r.log.InfoContext(ctx, "secret rotated", "secret", name, "store", ref.Store, "version", s.Version)
	}
	e.value, e.version, e.fetched, e.expires, e.retryAt, e.lastErr = s.Value, s.Version, now, s.ExpiresAt, time.Time{}, nil
	return e.value, nil
}

func (r *Resolver) entry(name string) *entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[name]
	if !ok {
		e = &entry{}
		r.entries[name] = e
	}
	return e
}

// fresh reports whether e may be used without reading it again.
func (r *Resolver) fresh(e *entry, now time.Time) bool {
	if now.Sub(e.fetched) >= r.refresh {
		return false
	}
	return e.expires.IsZero() || now.Before(e.expires.Add(-leaseMargin))
}

// fallback serves the last value while it is still valid after a failed
// read, else the error.
func (r *Resolver) fallback(name string, e *entry, now time.Time) (string, error) {
	usable := e.value != "" && now.Before(e.fetched.Add(r.maxStale))
	if !e.expires.IsZero() {
		usable = e.value != "" && now.Before(e.expires)
	}
	if usable {
		r.log.Warn("secret store failing; using the last value", "secret", name, "read_at", e.fetched, "err", e.lastErr)
		return e.value, nil
	}
	return "", e.lastErr
}

func (r *Resolver) read(ctx context.Context, name string, ref Ref) (secrets.Secret, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	r.log.DebugContext(ctx, "read secret", "secret", name, "store", ref.Store, "path", ref.Path, "key", ref.Key)
	s, err := r.stores[ref.Store].Get(ctx, ref.Path, ref.Key)
	if err != nil {
		return secrets.Secret{}, fmt.Errorf("secret %s from store %s (%s): %w", name, ref.Store, ref.Path, err)
	}
	if s.Value == "" {
		return secrets.Secret{}, fmt.Errorf("secret %s from store %s (%s) is empty", name, ref.Store, ref.Path)
	}
	return s, nil
}
