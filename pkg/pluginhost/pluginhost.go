// Package pluginhost resolves plugin names from server.yaml and
// runner.yaml to builtin plugins or to out-of-process plugin binaries
// (DESIGN §23.2), and stops the processes it started.
package pluginhost

import (
	"context"
	"crypto"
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
// then used by name wherever a builtin name is accepted. It is either a
// local binary (Path) or a signed OCI artifact pinned by digest (OCI,
// Digest, PublicKeys).
type External struct {
	// Path is a local plugin binary.
	Path string `yaml:"path"`
	// OCI is oci://registry/repository; Digest pins the artifact and
	// PublicKeys are the PEM files of the keys trusted to have signed it
	// with cosign (DESIGN §23.3, ADR 0024).
	OCI        string   `yaml:"oci"`
	Digest     string   `yaml:"digest"`
	PublicKeys []string `yaml:"publicKeys"`
	// Env names host environment variables the plugin may read (for
	// example a token). Nothing else from the host environment reaches it.
	Env []string `yaml:"env"`
	// Config is the plugin's configuration when the setting that uses it
	// gives none.
	Config map[string]any `yaml:"config"`

	keys []crypto.PublicKey
}

// Options configures a Host.
type Options struct {
	// CacheDir holds verified OCI plugin binaries by digest. Required when
	// any plugin comes from OCI.
	CacheDir string
	// Secrets resolves the secrets plugins read (ADR 0038); nil reads the
	// environment.
	Secrets plugin.Secrets
}

// Host starts external plugins on demand. A nil *Host knows only builtins.
type Host struct {
	ext  map[string]External
	opts Options

	mu      sync.Mutex
	closers []io.Closer
}

// New checks the declared plugins and returns a host for them.
func New(ext map[string]External, opts ...Options) (*Host, error) {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	out := make(map[string]External, len(ext))
	for name, e := range ext {
		switch {
		case name == "":
			return nil, errors.New("plugins: empty name")
		case e.Path != "" && e.OCI != "":
			return nil, fmt.Errorf("plugins: %s: set path or oci, not both", name)
		case e.Path != "":
			abs, err := filepath.Abs(e.Path)
			if err != nil {
				return nil, fmt.Errorf("plugins: %s: %w", name, err)
			}
			e.Path = abs
		case e.OCI != "":
			if e.Digest == "" || len(e.PublicKeys) == 0 {
				return nil, fmt.Errorf("plugins: %s: an oci plugin needs digest and publicKeys", name)
			}
			if o.CacheDir == "" {
				return nil, fmt.Errorf("plugins: %s: no plugin cache directory", name)
			}
			for _, k := range e.PublicKeys {
				pub, err := LoadPublicKey(k)
				if err != nil {
					return nil, fmt.Errorf("plugins: %s: %w", name, err)
				}
				e.keys = append(e.keys, pub)
			}
		default:
			return nil, fmt.Errorf("plugins: %q needs a path or an oci ref", name)
		}
		out[name] = e
	}
	return &Host{ext: out, opts: o}, nil
}

// Open builds the plugin called name: the external plugin of that name
// if one is declared, else the builtin from reg.
func Open[T any](ctx context.Context, h *Host, reg *plugin.Registry[T], name string, cfg plugin.Config) (T, error) {
	var zero T
	if h == nil {
		return reg.New(ctx, name, cfg, plugin.Host{})
	}
	e, ok := h.ext[name]
	if !ok {
		return reg.New(ctx, name, cfg, h.plugin())
	}
	if slices.Contains(reg.Names(), name) {
		return zero, fmt.Errorf("external plugin %q has the name of a builtin; rename it", name)
	}
	if len(cfg) == 0 && len(e.Config) > 0 {
		cfg = plugin.Config(e.Config)
	}
	path := e.Path
	if e.OCI != "" {
		f, err := Fetch(ctx, Source{Ref: e.OCI, Digest: e.Digest, Keys: e.keys}, grpcadapter.KindOf[T](), h.opts.CacheDir)
		if err != nil {
			return zero, fmt.Errorf("external plugin %q: %w", name, err)
		}
		path = f.Path
	}
	p, closer, err := grpcadapter.Launch[T](ctx, path, cfg, grpcadapter.WithEnv(e.Env...), grpcadapter.WithHost(h.plugin()))
	if err != nil {
		return zero, fmt.Errorf("external plugin %q: %w", name, err)
	}
	h.mu.Lock()
	h.closers = append(h.closers, closer)
	h.mu.Unlock()
	return p, nil
}

// plugin is what builtin and external plugins are built with.
func (h *Host) plugin() plugin.Host { return plugin.Host{Secrets: h.opts.Secrets} }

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
