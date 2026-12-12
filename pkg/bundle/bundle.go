// Package bundle packs a directory of small files into a deterministic tar,
// so the same content always has the same sha256 digest. Skills (ADR 0025)
// and a pack's check rules (ADR 0050) are bundles: pushed once, pinned by
// digest in a resource, and checked against it wherever they are read.
package bundle

import (
	"archive/tar"
	"bufio"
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
)

// Limits on a bundle: instructions, configuration and small helper files.
// Large payloads belong in the repository or a data plan.
const (
	MaxBytes           = 4 << 20
	MaxFiles           = 200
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

// Bundle is a checked bundle.
type Bundle struct {
	// Files are sorted by path, with modes normalized to 0644 or 0755.
	Files []File
	// Tar is the canonical archive; Digest is "sha256:<hex>" of it.
	Tar    []byte
	Digest string
}

// FromDir reads the files under dir. Hidden files and directories (".git")
// are skipped; symlinks are rejected so a bundle cannot point outside.
func FromDir(dir string) ([]File, error) {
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
			return fmt.Errorf("%s is a symlink", rel)
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("%s is not a regular file", rel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > MaxBytes {
			return fmt.Errorf("%s is larger than %d bytes", rel, MaxBytes)
		}
		data, err := os.ReadFile(p) //nolint:gosec // p comes from walking the directory the user named
		if err != nil {
			return err
		}
		files = append(files, File{Path: filepath.ToSlash(rel), Mode: info.Mode().Perm(), Data: data})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	return files, nil
}

// New checks files and builds the canonical bundle.
func New(files []File) (Bundle, error) {
	if len(files) == 0 {
		return Bundle{}, errors.New("bundle is empty")
	}
	if len(files) > MaxFiles {
		return Bundle{}, fmt.Errorf("%d files, at most %d", len(files), MaxFiles)
	}
	norm := make([]File, len(files))
	seen := map[string]bool{}
	size := 0
	for i, f := range files {
		if err := checkPath(f.Path); err != nil {
			return Bundle{}, err
		}
		if seen[f.Path] {
			return Bundle{}, fmt.Errorf("duplicate file %s", f.Path)
		}
		seen[f.Path] = true
		mode := fs.FileMode(modeFile)
		if f.Mode&0o111 != 0 {
			mode = modeExecutable
		}
		norm[i] = File{Path: f.Path, Mode: mode, Data: f.Data}
		size += len(f.Data) + maxTarOverheadFile
	}
	if size > MaxBytes {
		return Bundle{}, fmt.Errorf("bundle is larger than %d bytes", MaxBytes)
	}
	sort.Slice(norm, func(i, j int) bool { return norm[i].Path < norm[j].Path })
	data, err := writeTar(norm)
	if err != nil {
		return Bundle{}, err
	}
	return Bundle{Files: norm, Tar: data, Digest: Digest(data)}, nil
}

// Digest is "sha256:<hex>" of data.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ValidDigest reports whether d has the form "sha256:<64 lowercase hex>".
func ValidDigest(d string) bool {
	h, ok := strings.CutPrefix(d, "sha256:")
	return ok && len(h) == 64 && strings.Trim(h, "0123456789abcdef") == ""
}

// Open checks that data has the given digest and is a canonical bundle.
func Open(data []byte, digest string) (Bundle, error) {
	if got := Digest(data); got != digest {
		return Bundle{}, fmt.Errorf("bundle digest is %s, want %s", got, digest)
	}
	b, err := Canonical(data)
	if err != nil {
		return Bundle{}, err
	}
	return b, nil
}

// Canonical reads data and checks it is the canonical tar of its files, as
// New builds it: the form a digest pins.
func Canonical(data []byte) (Bundle, error) {
	files, err := Unpack(data)
	if err != nil {
		return Bundle{}, err
	}
	b, err := New(files)
	if err != nil {
		return Bundle{}, err
	}
	if !bytes.Equal(b.Tar, data) {
		return Bundle{}, errors.New("bundle is not in canonical form")
	}
	return b, nil
}

// Unpack reads the files of a bundle tar without checking them; New checks.
func Unpack(data []byte) ([]File, error) {
	if len(data) > MaxBytes+tarBlock*4 {
		return nil, fmt.Errorf("bundle is larger than %d bytes", MaxBytes)
	}
	tr := tar.NewReader(bytes.NewReader(data))
	var files []File
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("tar entry %s is not a regular file", h.Name)
		}
		if len(files) >= MaxFiles {
			return nil, fmt.Errorf("more than %d files", MaxFiles)
		}
		body, err := io.ReadAll(io.LimitReader(tr, MaxBytes+1))
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		files = append(files, File{Path: h.Name, Mode: fs.FileMode(h.Mode).Perm(), Data: body})
	}
}

func checkPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) ||
		path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("invalid file path %q", p)
	}
	return nil
}

func writeTar(files []File) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		h := &tar.Header{Name: f.Path, Mode: int64(f.Mode), Size: int64(len(f.Data)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(h); err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		if _, err := tw.Write(f.Data); err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("tar: %w", err)
	}
	return buf.Bytes(), nil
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

// ScanSecrets reports lines that look like credentials. Bundles are shared
// across teams and copied into sandboxes, so one with any finding is
// refused.
func ScanSecrets(files []File) []Finding {
	var out []Finding
	for _, f := range files {
		sc := bufio.NewScanner(bytes.NewReader(f.Data))
		sc.Buffer(make([]byte, 64*1024), MaxBytes)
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
