package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/cobra"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
)

func newServerCmd() *cobra.Command {
	var (
		configPath string
		flags      server.Overrides
	)
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Run the control-plane server",
		Long: "Run the control-plane server against an existing PostgreSQL.\n" +
			"The schema must be up to date: run 'bloomery migrate up' first.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := server.ResolveConfig(configPath, os.Getenv, flags)
			if err != nil {
				return err
			}
			log := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))
			ctx, stop := signalContext(cmd.Context())
			defer stop()

			pending, err := store.HasPendingMigrations(ctx, cfg.Database.URL)
			if err != nil {
				return err
			}
			if pending {
				return errors.New("database schema is out of date: run 'bloomery migrate up'")
			}
			sc := serveConfig{Listen: cfg.Listen, PublicURL: cfg.PublicURL, DatabaseURL: cfg.Database.URL, DirectDatabaseURL: cfg.Database.DirectURL, SCM: cfg.SCM, Chat: cfg.Chat, Trackers: cfg.Trackers, Knowledge: cfg.Knowledge, SkillSources: cfg.Skills.Sources, ArtifactStore: cfg.ArtifactStore, Signer: cfg.Signer, Gateway: cfg.Gateway, Plugins: cfg.Plugins, PluginTrust: cfg.PluginTrust, Secrets: cfg.Secrets, EventSinks: cfg.EventSinks, Events: cfg.Events, Retention: cfg.Retention, Telemetry: cfg.Telemetry,
				CheckpointInterval: cfg.Audit.CheckpointInterval, OIDC: cfg.Auth.OIDC, SCIM: cfg.Auth.SCIM, TokenLogin: cfg.Auth.TokenLogin, SessionTTL: cfg.Auth.SessionTTL}
			if cfg.Auth.UsersFile != "" {
				if sc.Users, err = authn.Load(cfg.Auth.UsersFile); err != nil {
					return err
				}
			}
			return runServer(ctx, sc, log, nil)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "path to server.yaml")
	cmd.Flags().StringVar(&flags.Listen, "listen", "", fmt.Sprintf("listen address (default %q)", server.DefaultListen))
	cmd.Flags().StringVar(&flags.DatabaseURL, "database-url", "", "PostgreSQL URL (overrides "+server.EnvDatabaseURL+")")
	cmd.Flags().StringVar(&flags.UsersFile, "users-file", "", "static users and bearer tokens (overrides auth.usersFile)")
	cmd.Flags().BoolVar(&flags.NoAuth, "insecure-no-auth", false, "disable authentication and authorization (local testing only)")
	return cmd
}
