package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func newApplyCmd() *cobra.Command {
	var files []string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "apply -f <file|dir>...",
		Short: "Create or update resources from YAML or JSON files",
		Long: `Apply reads every document in the given files (multi-document YAML is
supported; a directory means its *.yaml, *.yml and *.json files, not
subdirectories), validates them locally, orders them so referenced resources
come first, and applies them one by one. It stops at the first rejection.`,
		Args: cobra.NoArgs,
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringArrayVarP(&files, "filename", "f", nil, "file or directory to apply (repeatable)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "run admission without writing anything")
	_ = cmd.MarkFlagRequired("filename")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		objs, err := loadObjects(files)
		if err != nil {
			return err
		}
		api.SortForApply(objs)
		c, err := newClients()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		for _, o := range objs {
			res, err := applyOne(cmd, c, o, dryRun)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(out, "%s %s\n", o.Ref(), opName(res)); err != nil {
				return err
			}
		}
		return nil
	}
	return cmd
}

// opName is how the CLI prints an apply result: created, updated, unchanged.
func opName(res *bloomeryv1.ApplyResponse) string {
	op := strings.ToLower(strings.TrimPrefix(res.GetOperation().String(), "OPERATION_"))
	if res.GetDryRun() {
		op += " (dry run)"
	}
	return op
}

func applyOne(cmd *cobra.Command, c clients, o api.Object, dryRun bool) (*bloomeryv1.ApplyResponse, error) {
	var specMap map[string]any
	if err := json.Unmarshal(o.Spec, &specMap); err != nil {
		return nil, fmt.Errorf("%s: decode spec: %w", o.Ref(), err)
	}
	spec, err := structpb.NewStruct(specMap)
	if err != nil {
		return nil, fmt.Errorf("%s: encode spec: %w", o.Ref(), err)
	}
	resp, err := c.resources.Apply(cmd.Context(), connect.NewRequest(&bloomeryv1.ApplyRequest{
		Resource: &bloomeryv1.Resource{
			ApiVersion: o.APIVersion, Kind: o.Kind,
			Metadata: &bloomeryv1.Metadata{Name: o.Metadata.Name, Scope: o.Metadata.Scope, Labels: o.Metadata.Labels},
			Spec:     spec,
		},
		DryRun: dryRun,
	}))
	if err != nil {
		return nil, rpcError("apply "+o.Ref(), err)
	}
	return resp.Msg, nil
}

// loadObjects reads and locally validates every document in paths.
func loadObjects(paths []string) ([]api.Object, error) {
	var files []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		if !info.IsDir() {
			files = append(files, p)
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		var found []string
		for _, e := range entries {
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if !e.IsDir() && (ext == ".yaml" || ext == ".yml" || ext == ".json") {
				found = append(found, filepath.Join(p, e.Name()))
			}
		}
		sort.Strings(found)
		files = append(files, found...)
	}
	var objs []api.Object
	seen := map[string]string{}
	for _, f := range files {
		docs, err := readDocuments(f)
		if err != nil {
			return nil, err
		}
		for i, doc := range docs {
			o, err := api.Parse(doc)
			if err != nil {
				return nil, fmt.Errorf("%s (document %d): %w", f, i+1, err)
			}
			where := fmt.Sprintf("%s (document %d)", f, i+1)
			if prev, dup := seen[o.Ref()]; dup {
				return nil, fmt.Errorf("%s: %s is also defined in %s", where, o.Ref(), prev)
			}
			seen[o.Ref()] = where
			objs = append(objs, o)
		}
	}
	if len(objs) == 0 {
		return nil, errors.New("no resources found")
	}
	return objs, nil
}

func readDocuments(file string) ([]map[string]any, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // reading the files the user named is the point
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var docs []map[string]any
	for i := 1; ; i++ {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s (document %d): %w", file, i, err)
		}
		if doc != nil { // skip empty documents (e.g. a trailing ---)
			docs = append(docs, doc)
		}
	}
}
