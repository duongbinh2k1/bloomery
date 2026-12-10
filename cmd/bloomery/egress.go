package main

import (
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/duongbinh2k1/bloomery/pkg/egress"
)

// newEgressProxyCmd runs the sandbox egress proxy. The docker sandbox starts
// it inside a sidecar container (DESIGN §13.3, ADR 0016); it is not meant to
// be run by hand.
func newEgressProxyCmd() *cobra.Command {
	var listen string
	var allow []string
	cmd := &cobra.Command{
		Use:    "egress-proxy",
		Short:  "Run the sandbox egress proxy (used by the docker sandbox)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rules, err := egress.ParseAllow(allow)
			if err != nil {
				return err
			}
			log := slog.New(slog.NewTextHandler(os.Stderr, nil))
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			log.Info("egress proxy listening", "addr", listen, "rules", len(rules))
			return egress.ListenAndServe(ctx, listen, egress.New(rules, log))
		},
	}
	cmd.Flags().StringVar(&listen, "listen", ":3128", "address to listen on")
	cmd.Flags().StringSliceVar(&allow, "allow", nil, "allowed host[:port] (repeatable, comma-separated)")
	return cmd
}
