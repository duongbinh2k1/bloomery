package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func newGetCmd() *cobra.Command {
	var scope, output string
	cmd := &cobra.Command{
		Use:   "get <kind> [name]",
		Short: "List resources of a kind, or show one resource",
		Example: `  bloomery get workflows --scope project/core-gl
  bloomery get workflow feature-delivery --scope project/core-gl -o yaml`,
		Args: cobra.RangeArgs(1, 2),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "scope (org, unit/<path>, project/<name>); lists every scope if empty")
	cmd.Flags().StringVarP(&output, "output", "o", "", "output format: table, yaml or json (default: table for lists, yaml for one resource)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		kind, err := resolveKind(singular(args[0]))
		if err != nil {
			return err
		}
		c, err := newClients()
		if err != nil {
			return err
		}
		if len(args) == 2 {
			resp, err := c.resources.Get(cmd.Context(), connect.NewRequest(&bloomeryv1.GetRequest{Kind: kind, Scope: scope, Name: args[1]}))
			if err != nil {
				return rpcError("get", err)
			}
			return printResources(cmd.OutOrStdout(), orDefault(output, "yaml"), []*bloomeryv1.Resource{resp.Msg.GetResource()}, true)
		}
		var all []*bloomeryv1.Resource
		token := ""
		for {
			resp, err := c.resources.List(cmd.Context(), connect.NewRequest(&bloomeryv1.ListRequest{Kind: kind, Scope: scope, PageToken: token}))
			if err != nil {
				return rpcError("list", err)
			}
			all = append(all, resp.Msg.GetResources()...)
			if token = resp.Msg.GetNextPageToken(); token == "" {
				break
			}
		}
		return printResources(cmd.OutOrStdout(), orDefault(output, "table"), all, false)
	}
	return cmd
}

func newDeleteCmd() *cobra.Command {
	var scope string
	cmd := &cobra.Command{
		Use:   "delete <kind> <name>",
		Short: "Delete a resource (soft delete; re-applying revives it)",
		Args:  cobra.ExactArgs(2),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "scope of the resource (empty for an Organization)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		kind, err := resolveKind(singular(args[0]))
		if err != nil {
			return err
		}
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.resources.Delete(cmd.Context(), connect.NewRequest(&bloomeryv1.DeleteRequest{Kind: kind, Scope: scope, Name: args[1]}))
		if err != nil {
			return rpcError("delete", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s deleted\n", displayRef(resp.Msg.GetResource()))
		return err
	}
	return cmd
}

// singular lets users type plural kinds ("workflows", "policies").
func singular(s string) string {
	for _, k := range api.Kinds() {
		if equalFoldPlural(k, s) {
			return k
		}
	}
	return s
}

func equalFoldPlural(kind, s string) bool {
	k, v := strings.ToLower(kind), strings.ToLower(s)
	if k[len(k)-1] == 'y' && v == k[:len(k)-1]+"ies" {
		return true
	}
	return v == k+"s"
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func printResources(w io.Writer, format string, items []*bloomeryv1.Resource, single bool) error {
	switch format {
	case "table":
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KIND\tSCOPE\tNAME\tGENERATION\tUPDATED")
		for _, r := range items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", r.GetKind(), orDefault(r.GetMetadata().GetScope(), "-"),
				r.GetMetadata().GetName(), r.GetStatus().GetGeneration(),
				r.GetStatus().GetUpdateTime().AsTime().UTC().Format(time.RFC3339))
		}
		return tw.Flush()
	case "json", "yaml":
		docs := make([]any, 0, len(items))
		for _, r := range items {
			doc, err := resourceDoc(r)
			if err != nil {
				return err
			}
			docs = append(docs, doc)
		}
		var v any = docs
		if single && len(docs) == 1 {
			v = docs[0]
		}
		if format == "json" {
			raw, err := jsonIndent(v)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(w, string(raw))
			return err
		}
		enc := yaml.NewEncoder(w)
		enc.SetIndent(2)
		if err := enc.Encode(v); err != nil {
			return fmt.Errorf("encode yaml: %w", err)
		}
		return enc.Close()
	default:
		return fmt.Errorf("unknown output format %q (use table, yaml or json)", format)
	}
}

// resourceDoc renders a resource in its apply-able shape, with server status.
func resourceDoc(r *bloomeryv1.Resource) (map[string]any, error) {
	md := map[string]any{"name": r.GetMetadata().GetName()}
	if s := r.GetMetadata().GetScope(); s != "" {
		md["scope"] = s
	}
	if l := r.GetMetadata().GetLabels(); len(l) > 0 {
		md["labels"] = l
	}
	return map[string]any{
		"apiVersion": r.GetApiVersion(),
		"kind":       r.GetKind(),
		"metadata":   md,
		"spec":       r.GetSpec().AsMap(),
		"status": map[string]any{
			"id":         r.GetStatus().GetId(),
			"generation": r.GetStatus().GetGeneration(),
			"createTime": r.GetStatus().GetCreateTime().AsTime().UTC().Format(time.RFC3339),
			"updateTime": r.GetStatus().GetUpdateTime().AsTime().UTC().Format(time.RFC3339),
		},
	}, nil
}

func newSchemaCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "schema", Short: "Resource JSON Schemas"}
	var outDir string
	export := &cobra.Command{
		Use:   "export [kind]",
		Short: "Write the JSON Schema of one kind to stdout, or of every kind to --out",
		Long:  "Schemas are generated by this binary; no server is needed. Use them for IDE validation of resource YAML.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				kind, err := resolveKind(args[0])
				if err != nil {
					return err
				}
				raw, err := api.Schema(kind)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
				return err
			}
			if outDir == "" {
				return errors.New("give a kind, or --out <dir> to export every kind")
			}
			if err := os.MkdirAll(outDir, 0o750); err != nil {
				return fmt.Errorf("create %s: %w", outDir, err)
			}
			for _, kind := range api.Kinds() {
				raw, err := api.Schema(kind)
				if err != nil {
					return err
				}
				path := filepath.Join(outDir, kind+".json")
				if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
					return fmt.Errorf("write %s: %w", path, err)
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), path); err != nil {
					return err
				}
			}
			return nil
		},
	}
	export.Flags().StringVar(&outDir, "out", "", "directory to write <Kind>.json files into")
	cmd.AddCommand(export)
	return cmd
}

func jsonIndent(v any) ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode json: %w", err)
	}
	return raw, nil
}
