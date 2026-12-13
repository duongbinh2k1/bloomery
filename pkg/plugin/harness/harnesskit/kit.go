// Package harnesskit holds what several harness plugins need to put a
// harness.Config into a sandbox the same way (DESIGN §15): skill bundles,
// MCP server configuration in each CLI's format, allowed-tool names, and
// reading JSONL events from a CLI's output. Plugins import it instead of
// copying it; it imports only pkg/.
package harnesskit

import (
	"fmt"
	"path"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// SafeName reports whether s may name a skill or an MCP server: it becomes
// a directory or a configuration key, so only [A-Za-z0-9._-] and never
// "." or "..".
func SafeName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if r != '-' && r != '_' && r != '.' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// SkillFiles lays each skill out as dir/<name>/<file>, refusing unsafe
// names and files that would leave the skill's directory.
func SkillFiles(dir string, skills []harness.Skill) ([]sandbox.File, error) {
	var files []sandbox.File
	for _, sk := range skills {
		if !SafeName(sk.Name) {
			return nil, fmt.Errorf("invalid skill name %q", sk.Name)
		}
		for _, f := range sk.Files {
			p := path.Clean(f.Path)
			if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
				return nil, fmt.Errorf("skill %s: file %q escapes the skill directory", sk.Name, f.Path)
			}
			files = append(files, sandbox.File{Path: path.Join(dir, sk.Name, p), Mode: f.Mode, Data: f.Data})
		}
	}
	return files, nil
}
