package harnessclaudecode

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

const agentsText = "Run make test before you finish."

// TestAgentsMD runs Prepare and one Run against the fake CLI, which expands
// the import in CLAUDE_CONFIG_DIR/CLAUDE.md the way Claude Code does, and
// checks what the agent is told and what the run log says.
func TestAgentsMD(t *testing.T) {
	cases := map[string]struct {
		version string            // FAKE_CLAUDE_VERSION
		files   map[string]string // workspace files besides AGENTS.md
		noAgent bool              // no AGENTS.md in the workspace
		memory  string            // what the agent is told
		probed  bool              // the CLI was asked for its version
		note    string            // a line in the run log
	}{
		"old CLI without CLAUDE.md gets AGENTS.md": {
			version: "2.1.116", memory: agentsText, probed: true, note: "CLI v2.1.116 does not read AGENTS.md itself",
		},
		"last version before native support": {
			version: "2.1.280", memory: agentsText, probed: true, note: "CLI v2.1.280",
		},
		"CLI that reads AGENTS.md itself": {version: "2.1.281", probed: true},
		"newer major":                     {version: "3.0.0", probed: true},
		"CLAUDE.md wins":                  {version: "2.1.116", files: map[string]string{"CLAUDE.md": "# ours"}},
		".claude/CLAUDE.md wins":          {version: "2.1.116", files: map[string]string{".claude/CLAUDE.md": "# ours"}},
		"CLAUDE.local.md wins":            {version: "2.1.116", files: map[string]string{"CLAUDE.local.md": "# mine"}},
		"no AGENTS.md":                    {version: "2.1.116", noAgent: true},
		"AGENTS.md is a directory":        {version: "2.1.116", noAgent: true, files: map[string]string{"AGENTS.md/x": "y"}},
		"unreadable version": {
			version: "none", probed: true, note: "could not read the CLI version",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sb, ws := box(t)
			if !tc.noAgent {
				write(t, filepath.Join(ws, "AGENTS.md"), agentsText+"\n")
			}
			for p, data := range tc.files {
				write(t, filepath.Join(ws, p), data)
			}
			h := New(Config{Command: []string{fakeCLI(t)}, Env: map[string]string{"FAKE_CLAUDE_VERSION": tc.version}})
			require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
			var log bytes.Buffer
			res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "p", Stdout: &log})
			require.NoError(t, err)
			require.Equal(t, 0, res.ExitCode)

			calls := read(t, filepath.Join(ws, configDir, "fake-calls.log"))
			require.Contains(t, calls, "memory="+tc.memory+"\n")
			_, statErr := os.Stat(filepath.Join(ws, harness.StateDir, "fake-version.log"))
			require.Equal(t, tc.probed, statErr == nil, "CLI asked for its version")
			if tc.note == "" {
				require.NotContains(t, log.String(), "AGENTS.md")
			} else {
				require.Contains(t, log.String(), tc.note)
			}
			for p := range tc.files {
				require.NotEqual(t, agentsImport, read(t, filepath.Join(ws, p)), "the repository's files are not touched")
			}
		})
	}
}

// TestAgentsMDRewrittenOnPrepare checks that a second Prepare in the same
// workspace drops an import the first one wrote once the repository has
// its own CLAUDE.md.
func TestAgentsMDRewrittenOnPrepare(t *testing.T) {
	sb, ws := box(t)
	write(t, filepath.Join(ws, "AGENTS.md"), agentsText)
	h := New(Config{Command: []string{fakeCLI(t)}, Env: map[string]string{"FAKE_CLAUDE_VERSION": "2.1.116"}})
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
	require.Equal(t, agentsImport, read(t, filepath.Join(ws, memoryFile)))
	write(t, filepath.Join(ws, "CLAUDE.md"), "# ours")
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
	require.Empty(t, read(t, filepath.Join(ws, memoryFile)))
}

func TestAgentsImportResolvesToWorkspaceRoot(t *testing.T) {
	require.Equal(t, "AGENTS.md", filepath.ToSlash(filepath.Clean(filepath.Join(configDir, agentsImport[1:len(agentsImport)-1]))))
}

func TestParseCLIVersion(t *testing.T) {
	cases := map[string]struct {
		want cliVersion
		ok   bool
	}{
		"2.1.116 (Claude Code)": {cliVersion{2, 1, 116}, true},
		"2.1.281":               {cliVersion{2, 1, 281}, true},
		"v2.2.0":                {cliVersion{2, 2, 0}, true},
		"":                      {},
		"Claude Code":           {},
		"2.1":                   {},
		"2.1.x (Claude Code)":   {},
		"2.1.-1":                {},
	}
	for in, tc := range cases {
		got, ok := parseCLIVersion(in)
		require.Equal(t, tc.ok, ok, in)
		require.Equal(t, tc.want, got, in)
	}
	require.True(t, cliVersion{2, 1, 280}.less(nativeAgentsMD))
	require.True(t, cliVersion{1, 9, 999}.less(nativeAgentsMD))
	require.False(t, cliVersion{2, 1, 281}.less(nativeAgentsMD))
	require.False(t, cliVersion{2, 2, 0}.less(nativeAgentsMD))
	require.Equal(t, "2.1.281", nativeAgentsMD.String())
}

func write(t *testing.T, p, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
}
