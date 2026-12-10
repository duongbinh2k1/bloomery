package main

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
)

func newMigrateCmd() *cobra.Command {
	var databaseURL string
	resolveURL := func() (string, error) {
		if databaseURL != "" {
			return databaseURL, nil
		}
		if v := os.Getenv(server.EnvDatabaseURL); v != "" {
			return v, nil
		}
		return "", errors.New("database url is required: set " + server.EnvDatabaseURL + " or --database-url")
	}

	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Manage the database schema (forward-only migrations)",
	}
	cmd.PersistentFlags().StringVar(&databaseURL, "database-url", "", "PostgreSQL URL (overrides "+server.EnvDatabaseURL+")")

	cmd.AddCommand(&cobra.Command{
		Use:   "up",
		Short: "Apply all pending migrations",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			url, err := resolveURL()
			if err != nil {
				return err
			}
			applied, err := store.MigrateUp(cmd.Context(), url)
			if err != nil {
				return err
			}
			if len(applied) == 0 {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "schema is up to date")
				return err
			}
			for _, v := range applied {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "applied %04d\n", v); err != nil {
					return err
				}
			}
			return nil
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show which migrations are applied",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			url, err := resolveURL()
			if err != nil {
				return err
			}
			migrations, err := store.MigrationStatus(cmd.Context(), url)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			// tabwriter buffers until Flush, which reports any write error.
			_, _ = fmt.Fprintln(tw, "VERSION\tSTATE\tAPPLIED AT\tFILE")
			for _, m := range migrations {
				state, at := "pending", "-"
				if m.Applied {
					state, at = "applied", m.AppliedAt.UTC().Format(time.RFC3339)
				}
				_, _ = fmt.Fprintf(tw, "%04d\t%s\t%s\t%s\n", m.Version, state, at, m.Name)
			}
			return tw.Flush()
		},
	})
	return cmd
}
