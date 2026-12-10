package policy

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/pkg/resource"
)

var update = flag.Bool("update", false, "rewrite golden files")

type scenario struct {
	Layers []struct {
		Name      string         `yaml:"name"`
		Mandatory map[string]any `yaml:"mandatory"`
		Defaults  map[string]any `yaml:"defaults"`
	} `yaml:"layers"`
}

// TestMergeGolden runs every testdata/merge/*.yaml scenario and compares the
// effective policy with the .golden.json next to it (-update rewrites them).
func TestMergeGolden(t *testing.T) {
	files, err := filepath.Glob("testdata/merge/*.yaml")
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(files), 15, "M1 requires at least 15 policy scenarios")

	reg := DefaultRegistry()
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".yaml")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			require.NoError(t, err)
			var sc scenario
			require.NoError(t, yaml.Unmarshal(raw, &sc))
			layers := make([]Layer, 0, len(sc.Layers))
			for _, l := range sc.Layers {
				layers = append(layers, Layer{Name: l.Name, Body: resource.PolicyBody{Mandatory: l.Mandatory, Defaults: l.Defaults}})
			}

			eff, err := reg.Merge(layers)
			require.NoError(t, err)

			got, err := json.MarshalIndent(eff, "", "  ")
			require.NoError(t, err)
			golden := strings.TrimSuffix(file, ".yaml") + ".golden.json"
			if *update {
				require.NoError(t, os.WriteFile(golden, append(got, '\n'), 0o600))
			}
			want, err := os.ReadFile(golden)
			require.NoError(t, err, "missing golden file: run go test ./internal/policy -update")
			require.JSONEq(t, string(want), string(got))
		})
	}
}

func TestMergeRejectsInvalidFields(t *testing.T) {
	tests := []struct {
		name string
		body resource.PolicyBody
		want string
	}{
		{"unknown field", resource.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"maxTokens": 10}}}, "org: mandatory: policy field agent.maxTokens: unknown policy field"},
		{"unknown top-level section", resource.PolicyBody{Defaults: map[string]any{"network": map[string]any{}}}, "policy field network: unknown policy field"},
		{"section is not an object", resource.PolicyBody{Mandatory: map[string]any{"agent": 5}}, "policy field agent: must be an object"},
		{"int field gets a fraction", resource.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"maxTurns": 2.5}}}, "must be an integer"},
		{"negative number", resource.PolicyBody{Mandatory: map[string]any{"budget": map[string]any{"runUsdMax": -1}}}, "must not be negative"},
		{"bool field gets a string", resource.PolicyBody{Mandatory: map[string]any{"evidence": map[string]any{"required": "yes"}}}, "must be a boolean"},
		{"list field gets a string", resource.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"allowedHarnesses": "mock"}}}, "must be a list of strings"},
		{"list with a non-string", resource.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"allowedHarnesses": []any{"mock", 1}}}}, "got element 1"},
		{"unknown enum level", resource.PolicyBody{Mandatory: map[string]any{"sandbox": map[string]any{"minIsolation": "vm"}}}, "must be one of process, container, microvm"},
	}
	reg := DefaultRegistry()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := reg.Merge([]Layer{{Name: "org", Body: tt.body}})
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestViolationString(t *testing.T) {
	reg := DefaultRegistry()
	eff, err := reg.Merge([]Layer{
		{Name: "unit/dev-center", Body: resource.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"maxTurns": 40}}}},
		{Name: "project/core-gl", Body: resource.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"maxTurns": 60}}}},
	})
	require.NoError(t, err)
	require.Len(t, eff.ViolationsBy("project/core-gl"), 1)
	require.Empty(t, eff.ViolationsBy("unit/dev-center"))
	require.Equal(t,
		"agent.maxTurns: project/core-gl sets 60, looser than 40 set by unit/dev-center (ceiling)",
		eff.Violations[0].String())
}

func TestNewRegistryRejectsBadFields(t *testing.T) {
	tests := []struct {
		name   string
		fields []Field
		want   string
	}{
		{"duplicate", []Field{{Path: "a.b", Op: Ceiling, Type: TypeInt}, {Path: "a.b", Op: Ceiling, Type: TypeInt}}, "already registered"},
		{"overlap", []Field{{Path: "a.b", Op: Ceiling, Type: TypeInt}, {Path: "a.b.c", Op: Ceiling, Type: TypeInt}}, "overlaps"},
		{"op does not fit type", []Field{{Path: "a.b", Op: Subset, Type: TypeInt}}, "does not apply"},
		{"ordered without levels", []Field{{Path: "a.b", Op: Ordered, Type: TypeEnum}}, "at least two levels"},
		{"bad path", []Field{{Path: ".a", Op: Ceiling, Type: TypeInt}}, "invalid path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewRegistry(tt.fields...)
			require.ErrorContains(t, err, tt.want)
		})
	}
}
