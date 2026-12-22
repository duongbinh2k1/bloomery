// Package sandbox is the conformance suite for sandbox.Provider (DESIGN §23.4).
//
// Run it against any provider:
//
//	go test ./conformance/sandbox -args -provider=process
//
// The suite assumes a POSIX shell (`sh`) inside the sandbox.
package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Workdir is the workspace mount target the suite uses.
const Workdir = "/workspace"

// Run checks p against the sandbox contract.
func Run(t *testing.T, p sandbox.Provider) {
	t.Helper()
	info := p.Info()
	require.NotEmpty(t, info.Name, "Info().Name")
	require.Positive(t, info.Isolation.Rank(), "Info().Isolation must be a known level")

	t.Run("exec", func(t *testing.T) { testExec(t, p, info.Isolation.AtLeast(sandbox.IsolationContainer)) })
	t.Run("env is clean", func(t *testing.T) { testCleanEnv(t, p) })
	t.Run("files", func(t *testing.T) { testFiles(t, p) })
	t.Run("workspace mount", func(t *testing.T) { testMount(t, p) })
	t.Run("paths cannot escape", func(t *testing.T) { testEscape(t, p) })
	t.Run("timeout and cancel", func(t *testing.T) { testTimeout(t, p) })
	t.Run("optional features", func(t *testing.T) { testOptional(t, p) })
	t.Run("destroy", func(t *testing.T) { testDestroy(t, p) })
	if info.Isolation.AtLeast(sandbox.IsolationContainer) {
		t.Run("destroy stops background processes", func(t *testing.T) { testDestroyStops(t, p) })
	}
	t.Run("read-only mount", func(t *testing.T) { testReadOnly(t, p) })
	t.Run("stdio helpers", func(t *testing.T) { testStdio(t, p) })
	if tb, ok := p.(sandbox.TemplateBuilder); ok {
		t.Run("template build", func(t *testing.T) { testTemplate(t, p, tb) })
	}
}

// TemplateImage is the base image the template test builds on; providers
// that build templates must be able to pull it.
var TemplateImage = "docker.io/library/alpine:3.20"

func testTemplate(t *testing.T, p sandbox.Provider, tb sandbox.TemplateBuilder) {
	spec := sandbox.TemplateSpec{Name: "conformance", Image: TemplateImage,
		Setup: []string{"mkdir -p /opt/bloomery-conformance", "echo baked > /opt/bloomery-conformance/marker"}}
	ref, err := tb.BuildTemplate(t.Context(), spec, nil)
	require.NoError(t, err)
	require.NotEmpty(t, ref.Image)
	again, err := tb.BuildTemplate(t.Context(), spec, nil)
	require.NoError(t, err)
	require.Equal(t, ref, again, "the same spec yields the same cached ref")

	sb, err := p.Create(t.Context(), sandbox.Spec{Template: ref, Workdir: Workdir,
		Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: Workdir}}, Timeout: time.Minute})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	out, _, _ := sh(t, sb, "cat /opt/bloomery-conformance/marker", nil)
	require.Equal(t, "baked\n", out, "setup ran at build time")

	other := spec
	other.Setup = append([]string{}, spec.Setup...)
	other.Setup[1] = "echo other > /opt/bloomery-conformance/marker"
	ref2, err := tb.BuildTemplate(t.Context(), other, nil)
	require.NoError(t, err)
	require.NotEqual(t, ref.Image, ref2.Image, "different setup, different image")

	require.Error(t, tb.RemoveTemplate(t.Context(), ref), "a sandbox still uses it")
	out, _, _ = sh(t, sb, "cat /opt/bloomery-conformance/marker", nil)
	require.Equal(t, "baked\n", out, "the sandbox survives")
	require.NoError(t, sb.Destroy(t.Context()))
	for range 2 {
		require.NoError(t, tb.RemoveTemplate(t.Context(), ref), "removing twice is fine")
	}
	require.NoError(t, tb.RemoveTemplate(t.Context(), ref2))
	require.NoError(t, tb.RemoveTemplate(t.Context(), sandbox.TemplateRef{Image: spec.Image}), "the base image is not ours")
	rebuilt, err := tb.BuildTemplate(t.Context(), spec, nil)
	require.NoError(t, err)
	require.Equal(t, ref.Image, rebuilt.Image, "built again on the next use")
	require.NoError(t, tb.RemoveTemplate(t.Context(), rebuilt))
}

func create(t *testing.T, p sandbox.Provider, mounts ...sandbox.Mount) (sandbox.Sandbox, string) {
	t.Helper()
	ws := t.TempDir()
	spec := sandbox.Spec{
		Workdir: Workdir,
		Mounts:  append([]sandbox.Mount{{Source: ws, Target: Workdir}}, mounts...),
		Env:     map[string]string{"SPEC_VAR": "from-spec"},
		Timeout: 2 * time.Minute,
	}
	sb, err := p.Create(t.Context(), spec)
	require.NoError(t, err)
	require.NotEmpty(t, sb.ID())
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	return sb, ws
}

func sh(t *testing.T, sb sandbox.Sandbox, script string, env map[string]string) (string, string, sandbox.ExecResult) {
	t.Helper()
	var out, errOut bytes.Buffer
	res, err := sb.Exec(t.Context(), sandbox.ExecRequest{
		Cmd: []string{"sh", "-c", script}, Env: env, Stdout: &out, Stderr: &errOut,
	})
	require.NoError(t, err)
	return out.String(), errOut.String(), res
}

// realPaths: commands see sandbox paths (container and above). A process
// sandbox has no path namespace, so commands see host paths there.
func testExec(t *testing.T, p sandbox.Provider, realPaths bool) {
	sb, _ := create(t, p)
	out, errOut, res := sh(t, sb, `echo hello; echo oops >&2; pwd`, nil)
	require.Equal(t, 0, res.ExitCode)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Equal(t, "hello", lines[0])
	if realPaths {
		require.Equal(t, Workdir, lines[len(lines)-1], "commands start in Spec.Workdir")
	}
	require.Equal(t, "oops\n", errOut)

	_, _, res = sh(t, sb, `exit 7`, nil)
	require.Equal(t, 7, res.ExitCode, "a failing command is a result, not an error")

	out, _, _ = sh(t, sb, `echo "$SPEC_VAR/$REQ_VAR"`, map[string]string{"REQ_VAR": "from-req"})
	require.Equal(t, "from-spec/from-req\n", out)

	require.NoError(t, sb.PutFiles(t.Context(), []sandbox.File{{Path: "sub/x.txt", Data: []byte("x"), Mode: 0o644}}))
	var o bytes.Buffer
	_, err := sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"cat", "x.txt"}, Dir: "sub", Stdout: &o})
	require.NoError(t, err)
	require.Equal(t, "x", o.String(), "relative Dir resolves against the workdir")

	var in bytes.Buffer
	in.WriteString("piped")
	o.Reset()
	_, err = sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"cat"}, Stdin: &in, Stdout: &o})
	require.NoError(t, err)
	require.Equal(t, "piped", o.String())

	_, err = sb.Exec(t.Context(), sandbox.ExecRequest{})
	require.Error(t, err, "an empty command is an error")
}

func testCleanEnv(t *testing.T, p sandbox.Provider) {
	t.Setenv("BLOOMERY_CONFORMANCE_SECRET", "must-not-leak")
	sb, _ := create(t, p)
	out, _, _ := sh(t, sb, `env`, nil)
	require.NotContains(t, out, "must-not-leak", "the host environment must not reach the sandbox")
	home, _, _ := sh(t, sb, `echo "$HOME"; test -w "$HOME" && echo writable`, nil)
	require.Contains(t, home, "writable", "HOME exists and is writable")
}

func testFiles(t *testing.T, p sandbox.Provider) {
	sb, _ := create(t, p)
	ctx := t.Context()
	require.NoError(t, sb.PutFiles(ctx, []sandbox.File{
		{Path: "a.txt", Data: []byte("alpha"), Mode: 0o644},
		{Path: "bin/run.sh", Data: []byte("#!/bin/sh\necho ran\n"), Mode: 0o755},
		{Path: Workdir + "/abs.txt", Data: []byte("abs"), Mode: 0o600},
	}))
	files, err := sb.GetFiles(ctx, []string{"a.txt", "bin/run.sh", "abs.txt"})
	require.NoError(t, err)
	require.Len(t, files, 3)
	require.Equal(t, "alpha", string(files[0].Data))
	require.Equal(t, "abs", string(files[2].Data))
	require.NotZero(t, files[1].Mode&0o100, "the executable bit survives")
	out, _, _ := sh(t, sb, `./bin/run.sh`, nil)
	require.Equal(t, "ran\n", out)

	_, err = sb.GetFiles(ctx, []string{"missing.txt"})
	require.ErrorIs(t, err, os.ErrNotExist)
}

func testMount(t *testing.T, p sandbox.Provider) {
	sb, ws := create(t, p)
	require.NoError(t, os.WriteFile(filepath.Join(ws, "host.txt"), []byte("from host"), 0o644))
	out, _, _ := sh(t, sb, `cat host.txt; echo made > made.txt`, nil)
	require.Equal(t, "from host", out)
	got, err := os.ReadFile(filepath.Join(ws, "made.txt"))
	require.NoError(t, err)
	require.Equal(t, "made\n", string(got), "writes in the workspace reach the host")

	require.NoError(t, sb.Destroy(t.Context()))
	_, err = os.Stat(filepath.Join(ws, "made.txt"))
	require.NoError(t, err, "Destroy keeps mounted host directories")
}

func testEscape(t *testing.T, p sandbox.Provider) {
	sb, _ := create(t, p)
	ctx := t.Context()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	for _, bad := range []string{"../../../../../../" + outside, "a/../../escape.txt"} {
		err := sb.PutFiles(ctx, []sandbox.File{{Path: bad, Data: []byte("x"), Mode: 0o644}})
		if err == nil {
			_, statErr := os.Stat(outside)
			require.ErrorIs(t, statErr, os.ErrNotExist, "PutFiles(%q) wrote outside the sandbox", bad)
		}
	}
	_, err := sb.GetFiles(ctx, []string{"../../../../../../etc/hostname-not-for-you"})
	require.Error(t, err)
}

func testTimeout(t *testing.T, p sandbox.Provider) {
	sb, _ := create(t, p)
	start := time.Now()
	res, err := sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"sh", "-c", "sleep 30"}, Timeout: 300 * time.Millisecond})
	require.NoError(t, err)
	require.True(t, res.TimedOut)
	require.NotEqual(t, 0, res.ExitCode)
	require.Less(t, time.Since(start), 10*time.Second)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, err = sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", "sleep 30"}})
	require.Error(t, err, "a cancelled context is an error")
	require.Less(t, time.Since(start), 10*time.Second)
}

func testOptional(t *testing.T, p sandbox.Provider) {
	sb, _ := create(t, p)
	f := p.Info().Features
	if !f.Snapshot {
		_, err := sb.Snapshot(t.Context())
		require.ErrorIs(t, err, sandbox.ErrNotSupported)
	}
	if !f.Pause {
		require.ErrorIs(t, sb.Pause(t.Context()), sandbox.ErrNotSupported)
		require.ErrorIs(t, sb.Resume(t.Context()), sandbox.ErrNotSupported)
	}
}

func testDestroy(t *testing.T, p sandbox.Provider) {
	sb, _ := create(t, p)
	require.NoError(t, sb.Destroy(t.Context()))
	require.NoError(t, sb.Destroy(t.Context()), "Destroy is idempotent")
	_, err := sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"true"}})
	require.Error(t, err, "a destroyed sandbox cannot run commands")
	require.False(t, errors.Is(err, sandbox.ErrNotSupported))
}

// testDestroyStops: Destroy stops what commands left running in the
// background, detached ones too, so nothing writes to a mounted directory
// once it returns (ADR 0077). The runner checks and commits the agent's
// work tree only after that. A process sandbox cannot promise it.
func testDestroyStops(t *testing.T, p sandbox.Provider) {
	sb, ws := create(t, p)
	sh(t, sb, `(sleep 2; echo late > late.txt) >/dev/null 2>&1 &
if command -v setsid >/dev/null; then setsid sh -c 'sleep 2; echo late > detached.txt' >/dev/null 2>&1 & fi
true`, nil)
	require.NoError(t, sb.Destroy(t.Context()))
	time.Sleep(4 * time.Second)
	for _, f := range []string{"late.txt", "detached.txt"} {
		_, err := os.Stat(filepath.Join(ws, f))
		require.ErrorIs(t, err, os.ErrNotExist, "%s was written after Destroy returned", f)
	}
}

// testReadOnly: a read-only mount is readable and not writable, or the
// provider refuses to create the sandbox. Handing out a writable mount the
// caller asked to be read-only is never allowed (ADR 0050).
func testReadOnly(t *testing.T, p sandbox.Provider) {
	cache := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(cache, "c.txt"), []byte("cached"), 0o644))
	spec := sandbox.Spec{Workdir: Workdir, Timeout: 2 * time.Minute, Mounts: []sandbox.Mount{
		{Source: t.TempDir(), Target: Workdir}, {Source: cache, Target: "/cache", ReadOnly: true}}}
	sb, err := p.Create(t.Context(), spec)
	if err != nil {
		require.ErrorIs(t, err, sandbox.ErrNotSupported, "a provider that cannot enforce read-only mounts refuses them")
		return
	}
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	out, _, res := sh(t, sb, `cat /cache/c.txt && echo x > /cache/new.txt`, nil)
	require.Equal(t, "cached", out)
	require.NotEqual(t, 0, res.ExitCode, "read-only mounts are not writable")
	require.NoFileExists(t, filepath.Join(cache, "new.txt"))
}
