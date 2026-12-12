// Package gatewaypassthrough is the builtin `passthrough` gateway (DESIGN
// §16.1): no gateway at all. Runners call the model provider with a key of
// their own and the harness reports the cost. For development only: nothing
// enforces the budget while a task runs.
//
// It may only import pkg/.
package gatewaypassthrough

import (
	"context"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

// Name is the gateway's registered name.
const Name = "passthrough"

func init() {
	gateway.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (gateway.Gateway, error) {
		if err := cfg.Decode(&struct{}{}); err != nil {
			return nil, err
		}
		return Gateway{}, nil
	})
}

// Gateway issues no keys.
type Gateway struct{}

// Info implements gateway.Gateway.
func (Gateway) Info() gateway.Info { return gateway.Info{Name: Name} }

// IssueKey returns the zero Key: the runner keeps its own provider key.
func (Gateway) IssueKey(context.Context, gateway.KeyRequest) (gateway.Key, error) {
	return gateway.Key{}, nil
}

// Usage knows no keys.
func (Gateway) Usage(context.Context, string) (gateway.Usage, error) {
	return gateway.Usage{}, gateway.ErrUnknownKey
}

// RevokeKey has nothing to revoke.
func (Gateway) RevokeKey(context.Context, string) error { return nil }
