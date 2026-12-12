package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	knowledgesvc "github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// SCMResolver returns the provider configured for a repository provider name.
type SCMResolver func(provider string) (scm.Provider, error)

// NewSCMResolver builds every configured SCM provider up front, so a bad
// config fails at startup, and resolves them by name.
func NewSCMResolver(ctx context.Context, h *pluginhost.Host, cfgs map[string]map[string]any) (SCMResolver, error) {
	if err := notCIHook(cfgs, "an SCM"); err != nil {
		return nil, err
	}
	return resolver(cfgs, "SCM", func(name string, c plugin.Config) (scm.Provider, error) {
		return pluginhost.Open(ctx, h, scm.Builtins, name, c)
	})
}

// ChatResolver returns the chat provider configured under a name.
type ChatResolver func(name string) (chat.Provider, error)

// NewChatResolver builds every configured chat provider up front (ADR
// 0037). Chat providers are builtin only: no gRPC adapter exists for them.
func NewChatResolver(ctx context.Context, host plugin.Host, cfgs map[string]map[string]any) (ChatResolver, error) {
	return resolver(cfgs, "chat", func(name string, c plugin.Config) (chat.Provider, error) {
		return chat.Builtins.New(ctx, name, c, host)
	})
}

// NewKnowledgeConnectors builds every configured knowledge connector
// (ADR 0026). Connectors are builtin only.
func NewKnowledgeConnectors(ctx context.Context, host plugin.Host, cfgs map[string]PluginConfig) (map[string]knowledge.Connector, error) {
	out := make(map[string]knowledge.Connector, len(cfgs))
	for name, c := range cfgs {
		if !api.ValidName(name) {
			return nil, fmt.Errorf("knowledge connector name %q must be a DNS label", name)
		}
		if name == knowledgesvc.LessonsConnector {
			return nil, fmt.Errorf("knowledge connector name %q is the builtin connector of approved lessons", name)
		}
		k, err := knowledge.Builtins.New(ctx, c.Plugin, c.Config, host)
		if err != nil {
			return nil, fmt.Errorf("knowledge connector %s: %w", name, err)
		}
		out[name] = k
	}
	return out, nil
}

// TrackerResolver returns the issue tracker provider configured under a name.
type TrackerResolver func(name string) (tracker.Provider, error)

// NewTrackerResolver builds every configured tracker provider up front
// (ADR 0039). Tracker providers are builtin only. Their webhooks share
// /hooks/<provider>/ with SCM providers, so a name may not be both.
func NewTrackerResolver(ctx context.Context, host plugin.Host, cfgs, scmCfgs map[string]map[string]any) (TrackerResolver, error) {
	if err := notCIHook(cfgs, "a tracker"); err != nil {
		return nil, err
	}
	for name := range cfgs {
		if _, dup := scmCfgs[name]; dup {
			return nil, fmt.Errorf("%q is configured both as an SCM and as a tracker; webhooks could not tell them apart", name)
		}
	}
	return resolver(cfgs, "tracker", func(name string, c plugin.Config) (tracker.Provider, error) {
		return tracker.Builtins.New(ctx, name, c, host)
	})
}

// notCIHook refuses a provider named like the generic CI webhook, whose
// requests share /hooks/<provider>/ (ADR 0057).
func notCIHook(cfgs map[string]map[string]any, what string) error {
	if _, ok := cfgs[runs.CIHookProvider]; ok {
		return fmt.Errorf("%q cannot be configured as %s: /hooks/%s/ is the generic CI webhook", runs.CIHookProvider, what, runs.CIHookProvider)
	}
	return nil
}

// resolver opens every provider in cfgs and returns a lookup by name.
func resolver[T any](cfgs map[string]map[string]any, what string, open func(string, plugin.Config) (T, error)) (func(string) (T, error), error) {
	providers := make(map[string]T, len(cfgs))
	names := make([]string, 0, len(cfgs))
	for name, c := range cfgs {
		p, err := open(name, plugin.Config(c))
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", what, name, err)
		}
		providers[name] = p
		names = append(names, name)
	}
	slices.Sort(names)
	return func(name string) (T, error) {
		if p, ok := providers[name]; ok {
			return p, nil
		}
		var zero T
		return zero, fmt.Errorf("%s provider %q is not configured on this server (configured: %v)", what, name, names)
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

// NewEventSinks builds the configured event sinks (builtin only).
func NewEventSinks(ctx context.Context, host plugin.Host, cfgs []EventSinkConfig) ([]outbox.Sink, error) {
	out := make([]outbox.Sink, 0, len(cfgs))
	for _, c := range cfgs {
		s, err := events.Builtins.New(ctx, c.Plugin, plugin.Config(c.Config), host)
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

// NewArtifactStore builds the configured artifact store (builtin only).
func NewArtifactStore(ctx context.Context, host plugin.Host, c PluginConfig) (artifact.Store, error) {
	s, err := artifact.Builtins.New(ctx, c.Plugin, plugin.Config(c.Config), host)
	if err != nil {
		return nil, fmt.Errorf("artifact store %s: %w", c.Plugin, err)
	}
	return s, nil
}

// PluginInstalls turns the PluginInstall resources into external plugins
// named after them (DESIGN §23.3, ADR 0024), trusted by the server's
// plugin signing keys. Without keys none are loaded: the server never runs
// an artifact it cannot verify.
func PluginInstalls(ctx context.Context, svc *resource.Service, keys []string, log *slog.Logger) (map[string]pluginhost.External, error) {
	out := map[string]pluginhost.External{}
	var after [3]string
	for {
		items, more, err := svc.List(ctx, resource.ListQuery{Kind: api.KindPluginInstall, After: after})
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			var spec api.PluginInstallSpec
			if err := json.Unmarshal(it.Object.Spec, &spec); err != nil {
				return nil, fmt.Errorf("PluginInstall %s: %w", it.Object.Metadata.Name, err)
			}
			if len(keys) == 0 {
				log.WarnContext(ctx, "PluginInstall ignored: no pluginTrust.publicKeys configured", "plugin", it.Object.Metadata.Name)
				continue
			}
			out[it.Object.Metadata.Name] = pluginhost.External{OCI: spec.Ref, Digest: spec.Digest, PublicKeys: keys,
				Env: spec.Env, Config: spec.Config}
		}
		if !more || len(items) == 0 {
			return out, nil
		}
		m := items[len(items)-1].Object
		after = [3]string{m.Kind, m.Metadata.Scope, m.Metadata.Name}
	}
}
