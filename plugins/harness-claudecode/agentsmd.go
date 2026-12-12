package harnessclaudecode

// AGENTS.md for Claude Code CLIs that do not read it themselves (ADR 0055).
//
// Claude Code v2.1.277 and later read the repository's AGENTS.md when the
// working directory has no CLAUDE.md, .claude/CLAUDE.md or CLAUDE.local.md;
// sessions with telemetry turned off, as the harness runs them, do so from
// v2.1.281 (https://code.claude.com/docs/en/memory#agents-md). For an older
// CLI the harness does what that page recommends for sessions that cannot
// read AGENTS.md: an `@AGENTS.md` import in a CLAUDE.md. It puts the import
// in the user-level CLAUDE.md of its own CLAUDE_CONFIG_DIR, never in the
// repository, so nothing reaches the commit.

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// nativeAgentsMD is the first Claude Code version that reads AGENTS.md in
// every session the harness starts.
var nativeAgentsMD = cliVersion{2, 1, 281}

const (
	agentsFile = "AGENTS.md"
	// memoryFile is the user-level CLAUDE.md inside CLAUDE_CONFIG_DIR. The
	// harness owns it and rewrites it on every Prepare.
	memoryFile = configDir + "/CLAUDE.md"
	// probeNeeds is the probe's first line when the workspace has an
	// AGENTS.md and none of the files that make Claude Code ignore it.
	probeNeeds = "agents-md-without-claude-md"
)

// agentsImport is the memory file's content when the harness passes
// AGENTS.md: an import relative to the memory file (Claude Code resolves
// imports against the file that holds them).
var agentsImport = "@" + strings.Repeat("../", strings.Count(configDir, "/")+1) + agentsFile + "\n"

// probeScript prints probeNeeds and then the CLI's version when the
// workspace has an AGENTS.md and no CLAUDE.md that Claude Code would read
// instead; otherwise it prints nothing and does not start the CLI.
// "$0" "$@" is the configured command; it gets the same CLAUDE_CONFIG_DIR
// as a run, so it touches nothing outside the state directory. A CLI that fails or prints no
// version leaves the version line unparsable, which planAgentsMD reports.
const probeScript = `[ -f ` + agentsFile + ` ] || exit 0
for f in CLAUDE.md .claude/CLAUDE.md CLAUDE.local.md; do [ -e "$f" ] && exit 0; done
echo ` + probeNeeds + `
CLAUDE_CONFIG_DIR="$PWD/` + configDir + `" exec "$0" "$@" --version`

// agentsMDPlan is what Prepare decided about AGENTS.md.
type agentsMDPlan struct {
	// memory is the content of memoryFile ("" when nothing is passed).
	memory string
	// note is a line for the run log ("" when there is nothing to say).
	note string
}

// planAgentsMD probes the workspace and the CLI and decides whether the
// harness must pass AGENTS.md itself.
func (h *Harness) planAgentsMD(ctx context.Context, sb sandbox.Sandbox, env map[string]string) (agentsMDPlan, error) {
	var out bytes.Buffer
	cmd := append([]string{"sh", "-c", probeScript}, h.cfg.Command...)
	_, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: cmd, Env: env, Stdout: &out, Stderr: &bytes.Buffer{}})
	if err != nil {
		return agentsMDPlan{}, fmt.Errorf("claude-code: probe AGENTS.md: %w", err)
	}
	sc := bufio.NewScanner(&out)
	if !sc.Scan() || sc.Text() != probeNeeds {
		return agentsMDPlan{}, nil
	}
	var line string
	if sc.Scan() {
		line = sc.Text()
	}
	v, ok := parseCLIVersion(line)
	switch {
	case !ok:
		return agentsMDPlan{note: "claude-code: could not read the CLI version; AGENTS.md is left to the CLI, which reads it from v" + nativeAgentsMD.String()}, nil
	case v.less(nativeAgentsMD):
		return agentsMDPlan{memory: agentsImport,
			note: "claude-code: CLI v" + v.String() + " does not read AGENTS.md itself; the harness imports it from " + path.Base(memoryFile) + " in CLAUDE_CONFIG_DIR"}, nil
	}
	return agentsMDPlan{}, nil
}

// cliVersion is a Claude Code version, major.minor.patch.
type cliVersion [3]int

// parseCLIVersion reads the first field of `claude --version` output,
// "2.1.116 (Claude Code)".
func parseCLIVersion(s string) (cliVersion, bool) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return cliVersion{}, false
	}
	parts := strings.Split(strings.TrimPrefix(fields[0], "v"), ".")
	if len(parts) != 3 {
		return cliVersion{}, false
	}
	var v cliVersion
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return cliVersion{}, false
		}
		v[i] = n
	}
	return v, true
}

func (v cliVersion) less(w cliVersion) bool {
	for i := range v {
		if v[i] != w[i] {
			return v[i] < w[i]
		}
	}
	return false
}

func (v cliVersion) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }
