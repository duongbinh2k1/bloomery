// Package skill packs and checks Agent Skills bundles (ADR 0025): a
// directory with a SKILL.md at its root, stored as a deterministic tar so
// the same content always has the same sha256 digest.
package skill

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Limits on a bundle. A skill is instructions plus small helper files; large
// payloads belong in the repository or a data plan.
const (
	MaxBundleBytes     = 4 << 20
	MaxFiles           = 200
	MaxNameLen         = 63
	MaxDescriptionLen  = 1024
	ManifestFile       = "SKILL.md"
	modeFile           = 0o644
	modeExecutable     = 0o755
	tarBlock           = 512
	maxTarOverheadFile = 2 * tarBlock
)

// File is one file of a bundle, with a slash-separated relative path.
type File struct {
	Path string
	Mode fs.FileMode
	Data []byte
}

// Manifest is the SKILL.md front matter Bloomery reads.
type Manifest struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	// AllowedTools is the agent's tool list for the skill, if it sets one
	// (a space-separated string or a list); it counts towards the risk tier.
	AllowedTools yaml.Node `yaml:"allowed-tools"`
}

// Bundle is a checked bundle.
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

// FromDir reads a skill directory. Hidden files and directories (".git")
// are skipped; symlinks are rejected so a bundle cannot point outside.
func FromDir(dir string) (Bundle, error) {
	var files []File
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("skill: %s is a symlink", rel)
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("skill: %s is not a regular file", rel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > MaxBundleBytes {
			return fmt.Errorf("skill: %s is larger than %d bytes", rel, MaxBundleBytes)
		}
		data, err := os.ReadFile(p) //nolint:gosec // p comes from walking the directory the user named
		if err != nil {
			return err
		}
		files = append(files, File{Path: filepath.ToSlash(rel), Mode: info.Mode().Perm(), Data: data})
		return nil
	})
	if err != nil {
		return Bundle{}, fmt.Errorf("skill: read %s: %w", dir, err)
	}
	return New(files)
}

// New checks files and builds the canonical bundle.
func New(files []File) (Bundle, error) {
	if len(files) == 0 {
		return Bundle{}, errors.New("skill: bundle is empty")
	}
	if len(files) > MaxFiles {
		return Bundle{}, fmt.Errorf("skill: %d files, at most %d", len(files), MaxFiles)
	}
	norm := make([]File, len(files))
	seen := map[string]bool{}
	size := 0
	var manifest []byte
	for i, f := range files {
		if err := checkPath(f.Path); err != nil {
			return Bundle{}, err
		}
		if seen[f.Path] {
			return Bundle{}, fmt.Errorf("skill: duplicate file %s", f.Path)
		}
		seen[f.Path] = true
		mode := fs.FileMode(modeFile)
		if f.Mode&0o111 != 0 {
			mode = modeExecutable
		}
		norm[i] = File{Path: f.Path, Mode: mode, Data: f.Data}
		size += len(f.Data) + maxTarOverheadFile
		if f.Path == ManifestFile {
			manifest = f.Data
		}
	}
	if size > MaxBundleBytes {
		return Bundle{}, fmt.Errorf("skill: bundle is larger than %d bytes", MaxBundleBytes)
	}
	if manifest == nil {
		return Bundle{}, fmt.Errorf("skill: no %s at the bundle root", ManifestFile)
	}
	m, err := ParseManifest(manifest)
	if err != nil {
		return Bundle{}, err
	}
	sort.Slice(norm, func(i, j int) bool { return norm[i].Path < norm[j].Path })
	data, err := writeTar(norm)
	if err != nil {
		return Bundle{}, err
	}
	sum := sha256.Sum256(data)
	return Bundle{Manifest: m, Files: norm, Tar: data, Digest: "sha256:" + hex.EncodeToString(sum[:])}, nil
}

// Open checks that data has the given digest and is a valid bundle.
func Open(data []byte, digest string) (Bundle, error) {
	sum := sha256.Sum256(data)
	if got := "sha256:" + hex.EncodeToString(sum[:]); got != digest {
		return Bundle{}, fmt.Errorf("skill: bundle digest is %s, want %s", got, digest)
	}
	files, err := readTar(data)
	if err != nil {
		return Bundle{}, err
	}
	b, err := New(files)
	if err != nil {
		return Bundle{}, err
	}
	if b.Digest != digest {
		return Bundle{}, errors.New("skill: bundle is not in canonical form")
	}
	return b, nil
}

// Unpack reads the files of a bundle tar without checking them; New checks.
func Unpack(data []byte) ([]File, error) { return readTar(data) }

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

func checkPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) ||
		path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("skill: invalid file path %q", p)
	}
	return nil
}

func writeTar(files []File) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		h := &tar.Header{Name: f.Path, Mode: int64(f.Mode), Size: int64(len(f.Data)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(h); err != nil {
			return nil, fmt.Errorf("skill: tar: %w", err)
		}
		if _, err := tw.Write(f.Data); err != nil {
			return nil, fmt.Errorf("skill: tar: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("skill: tar: %w", err)
	}
	return buf.Bytes(), nil
}

func readTar(data []byte) ([]File, error) {
	if len(data) > MaxBundleBytes+tarBlock*4 {
		return nil, fmt.Errorf("skill: bundle is larger than %d bytes", MaxBundleBytes)
	}
	tr := tar.NewReader(bytes.NewReader(data))
	var files []File
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("skill: tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("skill: tar entry %s is not a regular file", h.Name)
		}
		if len(files) >= MaxFiles {
			return nil, fmt.Errorf("skill: more than %d files", MaxFiles)
		}
		body, err := io.ReadAll(io.LimitReader(tr, MaxBundleBytes+1))
		if err != nil {
			return nil, fmt.Errorf("skill: tar: %w", err)
		}
		files = append(files, File{Path: h.Name, Mode: fs.FileMode(h.Mode).Perm(), Data: body})
	}
}
