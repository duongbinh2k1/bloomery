package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

func newEvidenceCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "evidence", Short: "Export and check a run's attestations"}
	cmd.AddCommand(newEvidenceExportCmd(), newEvidenceVerifyRunCmd())
	return cmd
}

func newEvidenceExportCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "export RUN_ID",
		Short: "Write a run's evidence bundle (attestations and keys) as JSON",
		Args:  cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.evidence.ExportBundle(cmd.Context(), connect.NewRequest(&bloomeryv1.ExportBundleRequest{RunId: args[0]}))
		if err != nil {
			return rpcError("export bundle", err)
		}
		data := append(resp.Msg.GetBundle(), '\n')
		if out == "" || out == "-" {
			_, err = cmd.OutOrStdout().Write(data)
			return err
		}
		return os.WriteFile(out, data, 0o644) //nolint:gosec // a public bundle
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "write to this file instead of stdout")
	return cmd
}

func newEvidenceVerifyRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify-run RUN_ID",
		Short: "Verify a run's evidence on the server, with the keys it holds",
		Args:  cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.evidence.VerifyRun(cmd.Context(), connect.NewRequest(&bloomeryv1.VerifyRunRequest{RunId: args[0]}))
		if err != nil {
			return rpcError("verify run", err)
		}
		var rep evidence.Report
		if err := json.Unmarshal(resp.Msg.GetReport(), &rep); err != nil {
			return fmt.Errorf("decode report: %w", err)
		}
		return printReport(cmd.OutOrStdout(), rep)
	}
	return cmd
}

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func newVerifyCmd() *cobra.Command {
	var trust, repo string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "verify BUNDLE",
		Short: "Verify an evidence bundle offline",
		Long: `Verify checks every signature, the run → node → task digest chain and the
signer of each attestation, without contacting a server. By default it trusts
the keys in the bundle; --trust names a file with the keys to trust instead
(a bundle, or {"keys": [...]}, or a JSON array of keys). --repo also checks
that every commit the attestations name exists in that local repository.
Task attestations from process-isolated runners are reported as
low-assurance. Exits non-zero when the bundle is invalid.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := readInput(cmd, args[0])
			if err != nil {
				return err
			}
			var opts evidence.Options
			if trust != "" {
				if opts.Trust, err = readKeys(trust); err != nil {
					return err
				}
			}
			if repo != "" {
				opts.CheckCommit = func(sha string) error {
					if !commitSHA.MatchString(sha) {
						return errors.New("not a commit id")
					}
					c := exec.CommandContext(cmd.Context(), "git", "-C", repo, "cat-file", "-e", sha+"^{commit}") //nolint:gosec // sha is validated hex
					if c.Run() != nil {
						return fmt.Errorf("not in %s", repo)
					}
					return nil
				}
			}
			rep := evidence.VerifyJSON(raw, opts)
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				if err := enc.Encode(rep); err != nil {
					return err
				}
				if !rep.Valid {
					return errInvalidBundle
				}
				return nil
			}
			return printReport(cmd.OutOrStdout(), rep)
		},
	}
	cmd.Flags().StringVar(&trust, "trust", "", "file with the public keys to trust instead of the bundle's")
	cmd.Flags().StringVar(&repo, "repo", "", "local git repository to look up attested commits in")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the report as JSON")
	return cmd
}

var errInvalidBundle = errors.New("evidence bundle is invalid")

func readInput(cmd *cobra.Command, name string) ([]byte, error) {
	if name == "-" {
		return io.ReadAll(cmd.InOrStdin())
	}
	raw, err := os.ReadFile(name) //nolint:gosec // operator-supplied path
	if err != nil {
		return nil, fmt.Errorf("read bundle: %w", err)
	}
	return raw, nil
}

func readKeys(name string) ([]evidence.Key, error) {
	raw, err := os.ReadFile(name) //nolint:gosec // operator-supplied path
	if err != nil {
		return nil, fmt.Errorf("read trust file: %w", err)
	}
	var keys []evidence.Key
	if json.Unmarshal(raw, &keys) == nil {
		return keys, nil
	}
	var obj struct {
		Keys []evidence.Key `json:"keys"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("trust file %s: %w", name, err)
	}
	return obj.Keys, nil
}

// printReport writes a short report and returns errInvalidBundle when the
// bundle is invalid.
func printReport(w io.Writer, rep evidence.Report) error {
	counts := map[string]int{}
	for _, e := range rep.Entries {
		counts[e.Kind]++
	}
	if rep.Valid {
		_, _ = fmt.Fprintf(w, "✓ evidence valid: run %s, %d attestations (%d task, %d node, %d run)\n",
			rep.RunID, len(rep.Entries), counts[evidence.KindTask], counts[evidence.KindNode], counts[evidence.KindRun])
	} else {
		_, _ = fmt.Fprintf(w, "✗ evidence INVALID: run %s\n", rep.RunID)
	}
	for _, e := range rep.Errors {
		_, _ = fmt.Fprintf(w, "  bundle: %s\n", strings.TrimPrefix(e, "bundle: "))
	}
	for _, e := range rep.Entries {
		for _, msg := range e.Errors {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", e.Where(), msg)
		}
		if e.Valid && e.LowAssurance {
			_, _ = fmt.Fprintf(w, "  %s: low-assurance (signed by %s, process isolation)\n", e.Where(), e.Signer)
		}
	}
	if !rep.Valid {
		return errInvalidBundle
	}
	return nil
}
