package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/devenv"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
	bloomeryrunner "github.com/duongbinh2k1/bloomery/runner"
)

const (
	defaultDevDir    = ".bloomery"
	defaultDevListen = "127.0.0.1:8080"
)

func newDevCmd() *cobra.Command {
	var dir, listen string
	var withRunner, withDemo bool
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
			runnerDone := make(chan struct{})
			close(runnerDone)
			defer func() { <-runnerDone }()
			return runServer(ctx, serveConfig{Listen: listen, DatabaseURL: pg.URL(), Users: users, TokenLogin: true,
				ArtifactStore: server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": filepath.Join(dir, "artifacts")}},
				Signer:        server.DefaultSigner(filepath.Join(dir, "server-key.pem"))}, log, func(addr string) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Bloomery dev server: http://%s (Ctrl-C to stop)\n", addr)
				if withDemo {
					go devDemo(ctx, "http://"+addr, usersPath, dir, cmd.OutOrStdout(), log)
				}
				if withRunner {
					runnerDone = make(chan struct{})
					go func() {
						defer close(runnerDone)
						devRunner(ctx, "http://"+addr, usersPath, filepath.Join(dir, "runner"), log)
					}()
				}
			})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", defaultDevDir, "directory for local data")
	cmd.Flags().StringVar(&listen, "listen", defaultDevListen, "listen address")
	cmd.Flags().BoolVar(&withRunner, "runner", true, "also run a runner (process sandbox, mock harness) with data in --dir/runner")
	cmd.Flags().BoolVar(&withDemo, "demo", false, "apply the demo project (examples/workflows/demo.yaml) with a sample repository in --dir, to drive it from the UI")
	cmd.AddCommand(newDevSeedCmd())
	return cmd
}

// devDemo creates the demo repository once and applies the demo resources
// (again on every start; applying is idempotent).
func devDemo(ctx context.Context, url, usersFile, dir string, out io.Writer, log *slog.Logger) {
	n, err := seedDemo(ctx, url, usersFile, dir)
	if err != nil {
		log.ErrorContext(ctx, "demo", "error", err)
		return
	}
	_, _ = fmt.Fprintf(out, "Demo ready (%d resources): project greet, workflow demo.\n"+
		"Open %s and sign in with a token from %s: alice starts runs, bob reviews, admin owns the project.\n", n, url, usersFile)
}

// seedDemo creates <dir>/demo-repo.git once and applies the demo
// resources as admin. It returns how many resources were applied.
func seedDemo(ctx context.Context, url, usersFile, dir string) (int, error) {
	repo := filepath.Join(dir, "demo-repo.git")
	if _, err := os.Stat(repo); errors.Is(err, os.ErrNotExist) {
		if err := os.RemoveAll(filepath.Join(dir, "demo-repo")); err != nil {
			return 0, err
		}
		if repo, err = demoRepo(ctx, dir); err != nil {
			return 0, err
		}
	}
	tok, err := authn.TokenFor(usersFile, "admin")
	if err != nil {
		return 0, err
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		return 0, err
	}
	return applyDemo(ctx, clientsFor(url, tok), abs, demoOptions{})
}

// newDevSeedCmd is `bloomery dev seed`: the demo project of `dev --demo`
// against any server (the compose profile uses it).
func newDevSeedCmd() *cobra.Command {
	var server, usersFile, dir string
	cmd := &cobra.Command{
		Use:   "seed",
		Short: "Create the demo repository and apply the demo project to a running server",
		Long: "Create <repo-dir>/demo-repo.git (once) and apply the demo resources as admin, reading admin's token\n" +
			"from --users-file. The server and its runners must see the repository at the same path.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			n, err := seedDemo(cmd.Context(), strings.TrimRight(server, "/"), usersFile, dir)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Demo ready (%d resources): project greet, workflow demo.\n", n)
			return err
		},
	}
	cmd.Flags().StringVar(&server, "server", defaultServer, "Bloomery server URL")
	cmd.Flags().StringVar(&usersFile, "users-file", filepath.Join(defaultDevDir, devUsersFile), "users file holding admin's token")
	cmd.Flags().StringVar(&dir, "repo-dir", defaultDevDir, "where the demo repository is created")
	return cmd
}

// newUsersCmd is `bloomery users init`: a users file with random tokens.
func newUsersCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "users", Short: "Manage the static users file (ADR 0011)"}
	var file string
	var ids []string
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Create a users file with random tokens (admin is org-admin); keeps an existing file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, created, err := authn.EnsureDevUsers(file, ids)
			if err != nil {
				return err
			}
			msg := "kept existing %s\n"
			if created {
				msg = "created %s (mode 0600); tokens are inside, keep it secret\n"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), msg, file)
			return err
		},
	}
	initCmd.Flags().StringVar(&file, "file", "users.yaml", "users file to create")
	initCmd.Flags().StringSliceVar(&ids, "users", authn.DevUserIDs, "user ids; admin becomes org-admin")
	cmd.AddCommand(initCmd)
	return cmd
}

// devRunnerRetry is how often the dev runner retries registration while
// the installation has no Organization yet.
const devRunnerRetry = 2 * time.Second

// devRunner runs the embedded dev runner. On first start it registers with
// a join token made as the dev admin, which needs an Organization: it
// waits for one (bloomery apply -f examples/).
func devRunner(ctx context.Context, url, usersFile, dir string, log *slog.Logger) {
	cfg := bloomeryrunner.Config{
		Server: url, Name: "dev-runner",
		CredentialFile: filepath.Join(dir, "secrets", "credential"), KeyFile: filepath.Join(dir, "secrets", "runner.key"),
		CacheDir: filepath.Join(dir, "cache"), WorkDir: filepath.Join(dir, "work"),
	}
	if _, err := os.Stat(cfg.CredentialFile); errors.Is(err, os.ErrNotExist) {
		tok, err := authn.TokenFor(usersFile, "admin")
		if err != nil {
			log.ErrorContext(ctx, "dev runner", "error", err)
			return
		}
		admin := clientsFor(url, tok)
		waiting := false
		for cfg.JoinToken == "" {
			resp, err := admin.admin.CreateJoinToken(ctx, connect.NewRequest(&bloomeryv1.CreateJoinTokenRequest{}))
			switch {
			case err == nil:
				cfg.JoinToken = resp.Msg.GetToken()
				continue
			case ctx.Err() != nil:
				return
			case !waiting:
				waiting = true
				log.InfoContext(ctx, "dev runner waits for an Organization before registering (bloomery apply -f examples/ --as admin)", "detail", err.Error())
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(devRunnerRetry):
			}
		}
	}
	r, err := bloomeryrunner.New(ctx, cfg, log)
	if err != nil {
		log.ErrorContext(ctx, "dev runner", "error", err)
		return
	}
	if err := r.Run(ctx); err != nil {
		log.ErrorContext(ctx, "dev runner", "error", err)
	}
}
