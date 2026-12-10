package main

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/duongbinh/bloomery/internal/authn"
	"github.com/duongbinh/bloomery/internal/devenv"
	"github.com/duongbinh/bloomery/internal/server"
	"github.com/duongbinh/bloomery/internal/store"
)

const (
	defaultDevDir    = ".bloomery"
	defaultDevListen = "127.0.0.1:8080"
)

func newDevCmd() *cobra.Command {
	var dir, listen string
	cmd := &cobra.Command{
		Use:   "dev",
		Short: "Run everything locally with an embedded PostgreSQL",
		Long: "Run the control plane locally. Data lives in --dir (default ./.bloomery);\n" +
			"the embedded PostgreSQL keeps its data there between runs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			ctx, stop := signalContext(cmd.Context())
			defer stop()

			log.InfoContext(ctx, "starting embedded postgres", "dir", filepath.Join(dir, "pg"))
			pg, err := devenv.StartPostgres(ctx, devenv.PostgresOptions{Dir: filepath.Join(dir, "pg")})
			if err != nil {
				return err
			}
			defer func() {
				log.InfoContext(ctx, "stopping embedded postgres")
				err = errors.Join(err, pg.Stop())
			}()

			applied, err := store.MigrateUp(ctx, pg.URL())
			if err != nil {
				return err
			}
			log.InfoContext(ctx, "migrations applied", "count", len(applied))

			usersPath := filepath.Join(dir, devUsersFile)
			users, created, err := authn.EnsureDevUsers(usersPath, authn.DevUserIDs)
			if err != nil {
				return err
			}
			if created {
				log.InfoContext(ctx, "created dev users with random tokens", "file", usersPath, "users", strings.Join(authn.DevUserIDs, ","))
			}
			return runServer(ctx, serveConfig{Listen: listen, DatabaseURL: pg.URL(), Users: users,
				ArtifactStore: server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": filepath.Join(dir, "artifacts")}}}, log, func(addr string) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Bloomery dev server: http://%s (Ctrl-C to stop)\n", addr)
			})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", defaultDevDir, "directory for local data")
	cmd.Flags().StringVar(&listen, "listen", defaultDevListen, "listen address")
	return cmd
}
