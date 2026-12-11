package skill

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func mk(t *testing.T, front string, files ...File) Bundle {
	t.Helper()
	all := append([]File{{Path: ManifestFile, Data: []byte("---\nname: s\ndescription: d\n" + front + "---\nbody\n")}}, files...)
	b, err := New(all)
	require.NoError(t, err)
	return b
}

func TestRiskTier(t *testing.T) {
	cases := map[string]struct {
		b    Bundle
		want int
	}{
		"text only":           {mk(t, "", File{Path: "ref/api.md", Data: []byte("see https://example.com")}), TierInstructions},
		"executable":          {mk(t, "", File{Path: "bin/run", Mode: 0o755, Data: []byte("echo hi")}), TierScripts},
		"script by extension": {mk(t, "", File{Path: "lint.py", Data: []byte("print(1)")}), TierScripts},
		"shebang":             {mk(t, "", File{Path: "tool", Data: []byte("#!/bin/sh\necho")}), TierScripts},
		"script calls out":    {mk(t, "", File{Path: "x.sh", Data: []byte("curl -s https://api")}), TierNetwork},
		"mcp tool":            {mk(t, "allowed-tools: Read mcp__jira__search\n"), TierNetwork},
		"web tool in list":    {mk(t, "allowed-tools: [Read, WebFetch]\n"), TierNetwork},
		"local tools in list": {mk(t, "allowed-tools: [Read, Grep]\n"), TierInstructions},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) { require.Equal(t, c.want, RiskTier(c.b)) })
	}
}

func TestFileRisk(t *testing.T) {
	require.Equal(t, TierInstructions, FileRisk(File{Path: "SKILL.md", Data: []byte("curl https://x")}), "text is not run")
	require.Equal(t, TierScripts, FileRisk(File{Path: "a.sh", Data: []byte("echo")}))
	require.Equal(t, TierNetwork, FileRisk(File{Path: "a.sh", Data: []byte("wget x")}))
}

func TestScanSecrets(t *testing.T) {
	clean := mk(t, "", File{Path: "a.md", Data: []byte("use $GITHUB_TOKEN from the environment\nsk-short\n")})
	require.Empty(t, ScanSecrets(clean))

	dirty := mk(t, "", File{Path: "conf/env", Data: []byte("x\nAWS_KEY=AKIA" + strings.Repeat("A", 16) + "\n")},
		File{Path: "db.md", Data: []byte("postgres://app:hunter22@db/x\n")})
	got := ScanSecrets(dirty)
	require.Len(t, got, 2)
	require.Equal(t, "conf/env:2: AWS access key", got[0].String())
	require.Equal(t, "db.md:1: credentials in URL", got[1].String())
}
