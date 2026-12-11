package skill

import (
	"bufio"
	"bytes"
	"fmt"
	"path"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Risk tiers (ADR 0025): what a skill can do beyond instructing the agent.
const (
	// TierInstructions: text only.
	TierInstructions = 0
	// TierScripts: ships files the agent can run.
	TierScripts = 1
	// TierNetwork: reaches MCP servers or network endpoints.
	TierNetwork = 2
)

// scriptExt are extensions of files an agent would run, executable or not.
var scriptExt = map[string]bool{
	".sh": true, ".bash": true, ".zsh": true, ".py": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true,
	".rb": true, ".pl": true, ".php": true, ".ps1": true, ".bat": true, ".cmd": true, ".go": true, ".lua": true,
}

// networkInScript: a script that fetches or calls out.
var networkInScript = regexp.MustCompile(`https?://|\b(curl|wget|nc|ncat|ssh|scp|rsync|ftp)\b|requests\.(get|post)|urllib|fetch\(|net/http|socket\.`)

// networkTools: tool names in allowed-tools that leave the sandbox.
var networkTools = regexp.MustCompile(`(?i)\bmcp__|\bWebFetch\b|\bWebSearch\b`)

// RiskTier derives the bundle's tier: 2 if a script reaches the network or
// the manifest allows MCP or web tools, 1 if it ships scripts, else 0.
func RiskTier(b Bundle) int {
	tier := TierInstructions
	for _, f := range b.Files {
		tier = max(tier, FileRisk(f))
	}
	if networkTools.MatchString(toolsText(b.Manifest)) {
		return TierNetwork
	}
	return tier
}

// FileRisk is what one file contributes to the bundle's tier: TierScripts
// for a script, TierNetwork for a script that reaches the network, else
// TierInstructions. Reviewers see it per file.
func FileRisk(f File) int {
	switch {
	case !isScript(f):
		return TierInstructions
	case networkInScript.Match(f.Data):
		return TierNetwork
	default:
		return TierScripts
	}
}

func isScript(f File) bool {
	return f.Mode&0o111 != 0 || scriptExt[strings.ToLower(path.Ext(f.Path))] || bytes.HasPrefix(f.Data, []byte("#!"))
}

func toolsText(m Manifest) string {
	n := m.AllowedTools
	switch n.Kind {
	case 0:
		return ""
	case yaml.ScalarNode:
		return n.Value
	}
	var parts []string
	for _, c := range n.Content {
		parts = append(parts, c.Value)
	}
	return strings.Join(parts, " ")
}

// Finding is a likely secret in a bundle. It names where, never what.
type Finding struct {
	Path string
	Line int
	Rule string
}

func (f Finding) String() string { return fmt.Sprintf("%s:%d: %s", f.Path, f.Line, f.Rule) }

var secretRules = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	{"AWS access key", regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{60,})\b`)},
	{"GitLab token", regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`)},
	{"Slack token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}\b`)},
	{"Anthropic API key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`)},
	{"OpenAI API key", regexp.MustCompile(`\bsk-(proj-)?[A-Za-z0-9_-]{32,}\b`)},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"Stripe live key", regexp.MustCompile(`\b[rs]k_live_[0-9A-Za-z]{20,}\b`)},
	{"JWT", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{"credentials in URL", regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]{3,}@`)},
}

// ScanSecrets reports lines that look like credentials. Skills are shared
// across teams and copied into sandboxes, so a bundle with any finding is
// refused (ADR 0025).
func ScanSecrets(b Bundle) []Finding {
	var out []Finding
	for _, f := range b.Files {
		sc := bufio.NewScanner(bytes.NewReader(f.Data))
		sc.Buffer(make([]byte, 64*1024), MaxBundleBytes)
		for line := 1; sc.Scan(); line++ {
			for _, r := range secretRules {
				if r.re.Match(sc.Bytes()) {
					out = append(out, Finding{Path: f.Path, Line: line, Rule: r.name})
				}
			}
		}
	}
	return out
}
