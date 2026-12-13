//go:build realagent

package harnesscli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// The shipped profiles against the installed CLIs, each spending a cent
// or so: one run, then a resume where the profile has one. The model goes
// through a gateway as in a real task:
//
//	BLOOMERY_CLI_GATEWAY_URL  gateway base URL, without /v1 (LiteLLM)
//	BLOOMERY_CLI_GATEWAY_KEY  a key for it, ideally capped
//	BLOOMERY_CLI_MODEL        the model name the gateway serves
//
// A test is skipped when its CLI is not on PATH or the variables are not
// set. examples/real-run/Containerfile.cli has the versions the profiles
// name; `go test -c -tags realagent` builds a binary to run inside it.
func TestRealCodex(t *testing.T)    { realProfile(t, "codex") }
func TestRealGemini(t *testing.T)   { realProfile(t, "gemini") }
func TestRealOpenCode(t *testing.T) { realProfile(t, "opencode") }
func TestRealAider(t *testing.T)    { realProfile(t, "aider") }

func realProfile(t *testing.T, name string) {
	_, cfg := example(t, "../../examples/harnesses/"+name+".yaml")
	cmd, _ := cfg["command"].([]any)
	require.NotEmpty(t, cmd)
	if _, err := exec.LookPath(cmd[0].(string)); err != nil {
		t.Skipf("%s not installed", cmd[0])
	}
	gw := harness.Config{
		GatewayURL: os.Getenv("BLOOMERY_CLI_GATEWAY_URL"),
		VirtualKey: os.Getenv("BLOOMERY_CLI_GATEWAY_KEY"),
		Model:      os.Getenv("BLOOMERY_CLI_MODEL"),
	}
	if gw.GatewayURL == "" || gw.VirtualKey == "" || gw.Model == "" {
		t.Skip("BLOOMERY_CLI_GATEWAY_URL, BLOOMERY_CLI_GATEWAY_KEY and BLOOMERY_CLI_MODEL are needed")
	}
	h, err := harness.Builtins.New(t.Context(), Name, cfg, plugin.Host{})
	require.NoError(t, err)
	sb, ws := box(t)
	require.NoError(t, h.Prepare(t.Context(), sb, gw))

	var log strings.Builder
	res, err := h.Run(t.Context(), sb, harness.RunRequest{
		Prompt: "Create the file hello.txt containing exactly the text: hi", Stdout: &log, Stderr: &log,
	})
	require.NoError(t, err, log.String())
	require.Equal(t, 0, res.ExitCode, log.String())
	require.Contains(t, read(t, filepath.Join(ws, "hello.txt")), "hi")
	t.Log(strings.TrimSpace(log.String()))
	if !h.Info().SupportsResume {
		return
	}
	require.NotEmpty(t, res.SessionID)
	require.Positive(t, res.Usage.InputTokens)
	again, err := h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{
		Prompt: "Append a second line to hello.txt with the text: bye", Stdout: &log, Stderr: &log,
	})
	require.NoError(t, err, log.String())
	require.Equal(t, 0, again.ExitCode, log.String())
	require.Equal(t, res.SessionID, again.SessionID)
	require.Contains(t, read(t, filepath.Join(ws, "hello.txt")), "bye")
}
