package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// rulesClient serves check rules by digest; everything else is unimplemented.
type rulesClient struct {
	bloomeryv1connect.RunnerServiceClient
	bundles map[string][]byte
}

func (c rulesClient) FetchCheckRules(_ context.Context, req *connect.Request[bloomeryv1.FetchCheckRulesRequest]) (*connect.Response[bloomeryv1.FetchCheckRulesResponse], error) {
	data, ok := c.bundles[req.Msg.GetDigest()]
	if !ok {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("not in the JobSpec"))
	}
	return connect.NewResponse(&bloomeryv1.FetchCheckRulesResponse{Bundle: data}), nil
}

// recordingProvider records the spec of the sandbox it is asked to create.
type recordingProvider struct {
	sandbox.Provider
	spec *sandbox.Spec
}

func (p recordingProvider) Create(_ context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	*p.spec = spec
	return nil, errors.New("recorded")
}

func rulesBundle(t *testing.T) bundle.Bundle {
	t.Helper()
	b, err := bundle.New([]bundle.File{
		{Path: "golangci.yml", Data: []byte("linters: {enable: [dupl]}\n")},
		{Path: "bin/arch-check", Mode: 0o755, Data: []byte("#!/bin/sh\n")},
	})
	require.NoError(t, err)
	return b
}

func TestCheckRulesMountedReadOnly(t *testing.T) {
	b := rulesBundle(t)
	spec := jobSpec{TaskID: "t1", Verify: &verifySpec{Rules: []ruleRef{{Pack: "go-service", Digest: b.Digest}}}}
	x, _, _ := newExec(t, spec)
	x.r.client = rulesClient{bundles: map[string][]byte{b.Digest: b.Tar}}
	dir := filepath.Join(t.TempDir(), "check-rules")

	require.NoError(t, x.prepareCheckRules(t.Context(), dir))
	data, err := os.ReadFile(filepath.Join(dir, "go-service", "golangci.yml"))
	require.NoError(t, err)
	require.Equal(t, "linters: {enable: [dupl]}\n", string(data))
	for path, mode := range map[string]os.FileMode{"golangci.yml": 0o444, "bin/arch-check": 0o555} {
		st, err := os.Stat(filepath.Join(dir, "go-service", path))
		require.NoError(t, err)
		require.Equal(t, mode, st.Mode().Perm(), path)
	}

	var got sandbox.Spec
	x.r.sandbox = recordingProvider{spec: &got}
	_, err = x.sandbox(t.Context(), t.TempDir(), true)
	require.ErrorContains(t, err, "recorded")
	require.Contains(t, got.Mounts, sandbox.Mount{Source: dir, Target: api.CheckRulesMount, ReadOnly: true})
	require.Equal(t, api.CheckRulesMount, got.Env[EnvCheckRules])
}

func TestCheckRulesNeedReadOnlyMounts(t *testing.T) {
	b := rulesBundle(t)
	x, _, _ := newExec(t, jobSpec{TaskID: "t1", Verify: &verifySpec{Rules: []ruleRef{{Pack: "go-service", Digest: b.Digest}}}})
	x.r.client = rulesClient{bundles: map[string][]byte{b.Digest: b.Tar}}
	require.NoError(t, x.prepareCheckRules(t.Context(), filepath.Join(t.TempDir(), "check-rules")))
	// The process sandbox cannot keep the rules read-only, so it refuses.
	_, err := x.sandbox(t.Context(), t.TempDir(), true)
	require.ErrorIs(t, err, sandbox.ErrNotSupported)
}

func TestCheckRulesFailures(t *testing.T) {
	b := rulesBundle(t)
	other, err := bundle.New([]bundle.File{{Path: "x", Data: []byte("x")}})
	require.NoError(t, err)
	for name, ref := range map[string]ruleRef{
		"wrong bytes for the digest": {Pack: "p", Digest: other.Digest},
		"server refuses":             {Pack: "p", Digest: "sha256:" + "cd"},
		"pack name leaves the dir":   {Pack: "../p", Digest: b.Digest},
	} {
		t.Run(name, func(t *testing.T) {
			x, _, _ := newExec(t, jobSpec{TaskID: "t1", Verify: &verifySpec{Rules: []ruleRef{ref}}})
			x.r.client = rulesClient{bundles: map[string][]byte{b.Digest: b.Tar, other.Digest: b.Tar}}
			err := x.prepareCheckRules(t.Context(), filepath.Join(t.TempDir(), "check-rules"))
			var te *taskError
			require.ErrorAs(t, err, &te)
			require.Equal(t, "check_rules_failed", te.code)
			require.Empty(t, x.rulesDir)
		})
	}
	t.Run("no rules, no mount", func(t *testing.T) {
		x, _, _ := newExec(t, jobSpec{TaskID: "t1", Verify: &verifySpec{}})
		require.NoError(t, x.prepareCheckRules(t.Context(), t.TempDir()))
		_, ok := x.checkRulesMount()
		require.False(t, ok)
	})
}
