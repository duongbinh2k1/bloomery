package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
	bloomeryrunner "github.com/duongbinh2k1/bloomery/runner"
)

// newRunnerCmd is `bloomery runner --config runner.yaml` (DESIGN §27.2).
func newRunnerCmd() *cobra.Command {
	var path string
	cmd := &cobra.Command{
		Use:   "runner",
		Short: "Run a runner daemon that leases tasks from a server",
		Long: "Run a runner daemon. On first start it creates its signing key and registers with a join token\n" +
			"(joinToken, joinTokenFile or $BLOOMERY_JOIN_TOKEN; see 'bloomery runner-token create').",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadRunnerConfig(path)
			if err != nil {
				return err
			}
			ctx, stop := signalContext(cmd.Context())
			defer stop()
			log := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))
			bloomeryrunner.Version = version
			shutdownTracing, err := telemetry.Setup(ctx, cfg.Telemetry, "bloomery-runner")
			if err != nil {
				return err
			}
			defer func() { _ = shutdownTracing(context.WithoutCancel(ctx)) }()
			r, err := bloomeryrunner.New(ctx, cfg, log)
			if err != nil {
				return err
			}
			return r.Run(ctx)
		},
	}
	cmd.Flags().StringVar(&path, "config", "runner.yaml", "runner config file")
	return cmd
}

func loadRunnerConfig(path string) (bloomeryrunner.Config, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // operator-supplied config file
	if err != nil {
		return bloomeryrunner.Config{}, fmt.Errorf("runner config: %w", err)
	}
	var cfg bloomeryrunner.Config
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return bloomeryrunner.Config{}, fmt.Errorf("runner config %s: %w", path, err)
	}
	return cfg, nil
}
