// Package pluginhost resolves plugin names from server.yaml and
// runner.yaml to builtin plugins or to out-of-process plugin binaries
// (DESIGN §23.2), and stops the processes it started.
package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sync"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
)

// External is an out-of-process plugin, declared under `plugins:` and
// then used by name wherever a builtin name is accepted.
type External struct {
	// Path is the plugin binary.
	Path string `yaml:"path"`
	// Env names host environment variables the plugin may read (for
	// example a token). Nothing else from the host environment reaches it.
	Env []string `yaml:"env"`
}

// Host starts external plugins on demand. A nil *Host knows only builtins.
type Host struct {
	ext map[string]External

	mu      sync.Mutex
	closers []io.Closer
}

// New checks the declared plugins and returns a host for them.
func New(ext map[string]External) (*Host, error) {
	for name, e := range ext {
		if name == "" || e.Path == "" {
			return nil, fmt.Errorf("plugins: %q needs a path", name)
		}
		if !filepath.IsAbs(e.Path) {
			abs, err := filepath.Abs(e.Path)
			if err != nil {
				return nil, fmt.Errorf("plugins: %s: %w", name, err)
			}
			e.Path = abs
			ext[name] = e
		}
	}
	return &Host{ext: ext}, nil
}

// Open builds the plugin called name: the external plugin of that name
// if one is declared, else the builtin from reg.
func Open[T any](ctx context.Context, h *Host, reg *plugin.Registry[T], name string, cfg plugin.Config) (T, error) {
	var zero T
	if h == nil {
		return reg.New(name, cfg)
	}
	e, ok := h.ext[name]
	if !ok {
		return reg.New(name, cfg)
	}
	if slices.Contains(reg.Names(), name) {
		return zero, fmt.Errorf("external plugin %q has the name of a builtin; rename it", name)
	}
	p, closer, err := grpcadapter.Launch[T](ctx, e.Path, cfg, grpcadapter.WithEnv(e.Env...))
	if err != nil {
		return zero, fmt.Errorf("external plugin %q: %w", name, err)
	}
	h.mu.Lock()
	h.closers = append(h.closers, closer)
	h.mu.Unlock()
	return p, nil
}

// Close stops every plugin process the host started.
func (h *Host) Close() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var errs []error
	for _, c := range h.closers {
		errs = append(errs, c.Close())
	}
	h.closers = nil
	return errors.Join(errs...)
}
