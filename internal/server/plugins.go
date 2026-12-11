package server

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
)

// SCMResolver returns the provider configured for a repository provider name.
type SCMResolver func(provider string) (scm.Provider, error)

// NewSCMResolver builds every configured SCM provider up front, so a bad
// config fails at startup, and resolves them by name.
func NewSCMResolver(ctx context.Context, h *pluginhost.Host, cfgs map[string]map[string]any) (SCMResolver, error) {
	providers := make(map[string]scm.Provider, len(cfgs))
	for name, c := range cfgs {
		p, err := pluginhost.Open(ctx, h, scm.Builtins, name, plugin.Config(c))
		if err != nil {
			return nil, fmt.Errorf("scm %s: %w", name, err)
		}
		providers[name] = p
	}
	var once sync.Once
	var names []string
	return func(provider string) (scm.Provider, error) {
		if p, ok := providers[provider]; ok {
			return p, nil
		}
		once.Do(func() {
			for n := range providers {
				names = append(names, n)
			}
			slices.Sort(names)
		})
		return nil, fmt.Errorf("SCM provider %q is not configured on this server (configured: %v)", provider, names)
	}, nil
}

// NewSigner builds the configured server signer.
func NewSigner(ctx context.Context, h *pluginhost.Host, c PluginConfig) (signer.Signer, error) {
	s, err := pluginhost.Open(ctx, h, signer.Builtins, c.Plugin, plugin.Config(c.Config))
	if err != nil {
		return nil, fmt.Errorf("signer: %w", err)
	}
	return s, nil
}

// NewEventSinks builds the configured event sinks.
func NewEventSinks(cfgs []EventSinkConfig) ([]outbox.Sink, error) {
	out := make([]outbox.Sink, 0, len(cfgs))
	for _, c := range cfgs {
		s, err := events.Builtins.New(c.Plugin, plugin.Config(c.Config))
		if err != nil {
			return nil, fmt.Errorf("event sink %s: %w", c.Name, err)
		}
		out = append(out, outbox.Sink{Name: c.Name, Types: c.Types, Sink: s})
	}
	return out, nil
}

// NewGateway builds the configured model gateway; unset means passthrough.
func NewGateway(ctx context.Context, h *pluginhost.Host, c PluginConfig) (gateway.Gateway, error) {
	if c.Plugin == "" {
		c.Plugin = "passthrough"
	}
	g, err := pluginhost.Open(ctx, h, gateway.Builtins, c.Plugin, plugin.Config(c.Config))
	if err != nil {
		return nil, fmt.Errorf("gateway: %w", err)
	}
	return g, nil
}

// NewArtifactStore builds the configured artifact store.
func NewArtifactStore(c PluginConfig) (artifact.Store, error) {
	s, err := artifact.Builtins.New(c.Plugin, plugin.Config(c.Config))
	if err != nil {
		return nil, fmt.Errorf("artifact store %s: %w", c.Plugin, err)
	}
	return s, nil
}
