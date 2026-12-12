// Package skill packs and checks Agent Skills bundles (ADR 0025): a
// bundle (pkg/bundle) with a SKILL.md at its root.
package skill

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/pkg/bundle"
)

// Limits on a skill.
const (
	MaxBundleBytes    = bundle.MaxBytes
	MaxFiles          = bundle.MaxFiles
	MaxNameLen        = 63
	MaxDescriptionLen = 1024
	ManifestFile      = "SKILL.md"
)

// File is one file of a bundle, with a slash-separated relative path.
type File = bundle.File

// Manifest is the SKILL.md front matter Bloomery reads.
type Manifest struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	// AllowedTools is the agent's tool list for the skill, if it sets one
	// (a space-separated string or a list); it counts towards the risk tier.
	AllowedTools yaml.Node `yaml:"allowed-tools"`
}

// Bundle is a checked skill bundle.
type Bundle struct {
	Manifest Manifest
	Files    []File
	// Tar is the canonical archive; Digest is "sha256:<hex>" of it.
	Tar    []byte
	Digest string
}

var nameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidName reports whether name is a valid skill name: lowercase letters,
// digits and single hyphens, at most MaxNameLen characters.
func ValidName(name string) bool {
	return len(name) <= MaxNameLen && nameRe.MatchString(name)
}

// FromDir reads a skill directory (see bundle.FromDir).
func FromDir(dir string) (Bundle, error) {
	files, err := bundle.FromDir(dir)
	if err != nil {
		return Bundle{}, fmt.Errorf("skill: %w", err)
	}
	return New(files)
}

// New checks files and builds the canonical bundle.
func New(files []File) (Bundle, error) {
	b, err := bundle.New(files)
	if err != nil {
		return Bundle{}, fmt.Errorf("skill: %w", err)
	}
	return withManifest(b)
}

// Open checks that data has the given digest and is a valid skill bundle.
func Open(data []byte, digest string) (Bundle, error) {
	b, err := bundle.Open(data, digest)
	if err != nil {
		return Bundle{}, fmt.Errorf("skill: %w", err)
	}
	return withManifest(b)
}

// Unpack reads the files of a bundle tar without checking them; New checks.
func Unpack(data []byte) ([]File, error) { return bundle.Unpack(data) }

func withManifest(b bundle.Bundle) (Bundle, error) {
	for _, f := range b.Files {
		if f.Path == ManifestFile {
			m, err := ParseManifest(f.Data)
			if err != nil {
				return Bundle{}, err
			}
			return Bundle{Manifest: m, Files: b.Files, Tar: b.Tar, Digest: b.Digest}, nil
		}
	}
	return Bundle{}, fmt.Errorf("skill: no %s at the bundle root", ManifestFile)
}

// ParseManifest reads the YAML front matter of a SKILL.md.
func ParseManifest(data []byte) (Manifest, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return Manifest{}, fmt.Errorf("skill: %s must start with YAML front matter (---)", ManifestFile)
	}
	front, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return Manifest{}, fmt.Errorf("skill: %s front matter is not closed (---)", ManifestFile)
	}
	var m Manifest
	if err := yaml.Unmarshal([]byte(front), &m); err != nil {
		return Manifest{}, fmt.Errorf("skill: %s front matter: %w", ManifestFile, err)
	}
	switch {
	case !ValidName(m.Name):
		return Manifest{}, fmt.Errorf("skill: name %q must be lowercase letters, digits and hyphens, at most %d characters", m.Name, MaxNameLen)
	case strings.TrimSpace(m.Description) == "":
		return Manifest{}, errors.New("skill: description is required")
	case len(m.Description) > MaxDescriptionLen:
		return Manifest{}, fmt.Errorf("skill: description is longer than %d characters", MaxDescriptionLen)
	}
	return m, nil
}
