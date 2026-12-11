package grpcadapter

import (
	"testing"

	goplugin "github.com/hashicorp/go-plugin"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Connect serves factory and connects a client to it over gRPC in this
// process, as Launch would across processes. Conformance suites use it to
// run every builtin through the adapter.
func Connect[T any](t testing.TB, factory plugin.Factory[T], cfg plugin.Config) T {
	t.Helper()
	// Closing the client shuts the server down through go-plugin's
	// controller; stopping it again would race.
	client, _ := goplugin.TestPluginGRPCConn(t, false, PluginSet(factory))
	t.Cleanup(func() { _ = client.Close() })
	raw, err := client.Dispense(kindOf[T]())
	if err != nil {
		t.Fatalf("dispense: %v", err)
	}
	p, err := Init[T](t.Context(), raw, cfg)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	return p
}
