package sandbox

import (
	"bufio"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// StdioImage is a digest-pinned image with sh, cat and wget for the
// stdio helper checks (ADR 0076). Providers implementing
// sandbox.StdioAttacher must set it (see docker_test.go); empty skips the
// checks.
var StdioImage = ""

// testStdio: a helper's stdin and stdout reach the caller, its environment
// is set, it has no network without an allowlist, names are unique, and
// Close and Destroy stop it.
func testStdio(t *testing.T, p sandbox.Provider) {
	sb, _ := create(t, p)
	att, ok := sb.(sandbox.StdioAttacher)
	if !ok {
		t.Skip("the provider does not run stdio helpers")
	}
	if StdioImage == "" {
		t.Skip("conformance.StdioImage is not set")
	}
	ctx := t.Context()
	rw, err := att.AttachStdio(ctx, sandbox.StdioService{Name: "echo", Image: StdioImage,
		Command: []string{"sh", "-c", `echo "$GREETING"; (wget -T 3 -q -O- http://example.com >/dev/null 2>&1 && echo net || echo nonet); cat`},
		Env:     map[string]string{"GREETING": "hello"}})
	require.NoError(t, err)
	br := bufio.NewReader(rw)
	line := func() string {
		t.Helper()
		done := make(chan string, 1)
		go func() { s, _ := br.ReadString('\n'); done <- strings.TrimSpace(s) }()
		select {
		case s := <-done:
			return s
		case <-time.After(time.Minute):
			t.Fatal("no line from the helper")
			return ""
		}
	}
	require.Equal(t, "hello", line(), "the environment reaches the helper")
	require.Equal(t, "nonet", line(), "no network without an allowlist")
	_, err = io.WriteString(rw, "ping\n")
	require.NoError(t, err)
	require.Equal(t, "ping", line(), "stdin and stdout reach the caller")

	_, err = att.AttachStdio(ctx, sandbox.StdioService{Name: "echo", Image: StdioImage, Command: []string{"cat"}})
	require.Error(t, err, "helper names are unique")
	_, err = att.AttachStdio(ctx, sandbox.StdioService{Name: "other", Image: strings.Split(StdioImage, "@")[0], Command: []string{"cat"}})
	require.Error(t, err, "an image must be pinned by digest")

	require.NoError(t, rw.Close())
	require.NoError(t, rw.Close(), "Close is idempotent")

	rw2, err := att.AttachStdio(ctx, sandbox.StdioService{Name: "second", Image: StdioImage, Command: []string{"cat"}})
	require.NoError(t, err)
	require.NoError(t, sb.Destroy(ctx))
	_, err = io.ReadAll(rw2)
	require.NoError(t, err, "Destroy stops the helper: its stdout ends")
}
