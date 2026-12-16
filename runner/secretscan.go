package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/betterleaks/betterleaks/detect"
	"github.com/betterleaks/betterleaks/report"
	"github.com/betterleaks/betterleaks/sources"

	"github.com/duongbinh2k1/bloomery/pkg/glob"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// maxScanBytes is the largest file the secret scan reads (ADR 0032).
const maxScanBytes = 1 << 20

// secretFinding locates a secret without carrying it.
type secretFinding struct {
	Path string
	Line int
	Rule string
}

func (f secretFinding) String() string { return fmt.Sprintf("%s:%d (%s)", f.Path, f.Line, f.Rule) }

// scanFile is one file to scan, by workspace-relative slash path.
type scanFile struct {
	Path    string
	Content []byte
}

// secretScanner finds secrets in files and in text the runner sends to the
// server. Findings never hold the secret; secretsIn returns the values only
// so the caller can cut them out (ADR 0033).
type secretScanner interface {
	scan(ctx context.Context, files []scanFile) ([]secretFinding, error)
	redactor
}

// redactor lists the distinct secret values found in texts.
type redactor interface {
	secretsIn(ctx context.Context, texts []string) ([]string, error)
}

// Redaction markers (ADR 0033).
const (
	redactedMark = "[REDACTED]"
	withheldMark = "[withheld: secret redaction failed]"
	// minRedactLen keeps a short match from blanking out common words.
	minRedactLen = 8
)

// redactTexts replaces every secret found in texts with redactedMark. When
// the detector fails, the texts are withheld rather than sent unchecked.
func redactTexts(ctx context.Context, r redactor, texts []string) ([]string, error) {
	vals, err := r.secretsIn(ctx, texts)
	if err != nil {
		out := make([]string, len(texts))
		for i := range out {
			out[i] = withheldMark
		}
		return out, err
	}
	// Longest first, so a secret containing another is cut whole.
	slices.SortFunc(vals, func(a, b string) int { return len(b) - len(a) })
	out := make([]string, len(texts))
	for i, t := range texts {
		for _, v := range vals {
			t = strings.ReplaceAll(t, v, redactedMark)
		}
		out[i] = t
	}
	return out, nil
}

// betterleaks is the default scanner: Betterleaks' default rules, with
// inline allow comments ignored so an agent cannot allow its own secret.
// No validation pool is set, so it never calls a provider to test a key.
type betterleaks struct {
	mu sync.Mutex // a Detector runs one scan at a time
	d  *detect.Detector
}

func newBetterleaks() (*betterleaks, error) {
	d, err := detect.NewDetectorDefaultConfig()
	if err != nil {
		return nil, fmt.Errorf("secret scanner: %w", err)
	}
	d.IgnoreGitleaksAllow = true
	return &betterleaks{d: d}, nil
}

func (b *betterleaks) scan(ctx context.Context, files []scanFile) ([]secretFinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []secretFinding
	for res := range b.d.Run(ctx, fileSource(files)) {
		if res.Err != nil {
			return nil, res.Err
		}
		if packageVersion(res.Finding) {
			continue
		}
		out = append(out, secretFinding{Path: res.Finding.Attr(sources.AttrPath), Line: res.Finding.StartLine, Rule: res.Finding.RuleID})
	}
	return out, nil
}

func (b *betterleaks) secretsIn(ctx context.Context, texts []string) ([]string, error) {
	files := make([]scanFile, len(texts))
	for i, t := range texts {
		files[i] = scanFile{Content: []byte(t)}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for res := range b.d.Run(ctx, fileSource(files)) {
		if res.Err != nil {
			return nil, res.Err
		}
		v := res.Finding.Secret
		if v == "" {
			v = res.Finding.Match
		}
		if len(v) >= minRedactLen && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out, nil
}

// Betterleaks' generic-password rule takes a dependency whose name ends in
// "password" or "passwd" for a password: `"parse-passwd": "^1.0.0"`, which
// every lockfile of a project using gulp holds. Betterleaks fixed it in
// v2.0.0-rc.18 (betterleaks#558); packageVersion backports that filter with
// the same patterns until Bloomery moves to v2. Lockfiles are scanned, not
// skipped as Betterleaks' CLI does, since an agent writes them too.
var (
	packageNameBefore = regexp.MustCompile(`['"](?:@[a-z0-9~-][a-z0-9._~-]*/(?:[a-z0-9._~-]*-)?|[a-z0-9~][a-z0-9._~-]*-)$`)
	versionSecret     = regexp.MustCompile(`^[~^]?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?(?:\([^()\r\n]+\))*$`)
)

// packageVersion reports whether f is a dependency's version keyed by a
// package name (betterleaks#558).
func packageVersion(f report.Finding) bool {
	if f.RuleID != "generic-password" || !versionSecret.MatchString(f.Secret) {
		return false
	}
	i := strings.Index(f.Line, strings.TrimSpace(f.Match))
	return i >= 0 && packageNameBefore.MatchString(f.Line[:i])
}

// fileSource yields files already read into memory as fragments.
type fileSource []scanFile

func (fs fileSource) Fragments(ctx context.Context, yield sources.FragmentsFunc) error {
	for _, f := range fs {
		if err := ctx.Err(); err != nil {
			return err
		}
		frag := sources.Fragment{Raw: string(f.Content)}
		frag.SetAttr(sources.AttrPath, f.Path)
		if err := yield(frag, nil); err != nil {
			return err
		}
	}
	return nil
}

// scanSecrets fails the task when a file it changed holds a secret, before
// anything is committed (ADR 0032). Paths matching allow (the project's
// verify.secretAllow) and the harness's state directory, which is never
// committed, are skipped.
func (x *execution) scanSecrets(ctx context.Context, dir string, allow []string) error {
	if x.changed == nil {
		return fail("runner_error", "the workspace cannot list changes for the secret scan")
	}
	changed, err := x.changed(ctx)
	if err != nil {
		return fail("workspace_failed", "list changes: %v", err)
	}
	found, n, err := scanPaths(ctx, x.r.scanner, dir, changed, allow)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		x.secretScan = checkPassed
		x.system(ctx, "secret scan passed (%d file(s))", n)
		return nil
	}
	x.secretScan = checkFailed
	return fail("secret_detected", "the change contains %d likely secret(s); nothing was pushed. Remove them, keep files that should not be committed (installed dependencies, build output) out with .gitignore, or list fixture paths in the project's verify.secretAllow: %s",
		len(found), listFindings(found))
}

// scanPaths scans the workspace files at paths, skipping paths matching
// allow and the harness's state directory, which is never committed; n is
// the number of files read.
func scanPaths(ctx context.Context, s secretScanner, dir string, paths, allow []string) (found []secretFinding, n int, err error) {
	var files []scanFile
	size := 0
	flush := func() error {
		f, err := s.scan(ctx, files)
		if err != nil {
			return fail("runner_error", "secret scan: %v", err)
		}
		found, n, files, size = append(found, f...), n+len(files), nil, 0
		return nil
	}
	for _, p := range paths {
		// Lessons go to shared knowledge: secretAllow never covers them.
		if p == knowledgePath || p == harness.StateDir || strings.HasPrefix(p, harness.StateDir+"/") ||
			(p != lessonsPath && slices.ContainsFunc(allow, func(g string) bool { return glob.Match(g, p) })) {
			continue
		}
		content, ok, err := readScannable(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			return nil, 0, fail("workspace_failed", "secret scan: read %s: %v", p, err)
		}
		if !ok {
			continue
		}
		files, size = append(files, scanFile{Path: p, Content: content}), size+len(content)
		// A whole repository is scanned in batches, not held in memory.
		if size >= maxScanBatchBytes {
			if err := flush(); err != nil {
				return nil, 0, err
			}
		}
	}
	if err := flush(); err != nil {
		return nil, 0, err
	}
	return found, n, nil
}

// maxScanBatchBytes bounds the file contents held for one scan.
const maxScanBatchBytes = 32 << 20

// maxListedFindings bounds the findings a message names.
const maxListedFindings = 20

// listFindings names findings by path, line and rule, never the secret.
func listFindings(found []secretFinding) string {
	names := make([]string, 0, min(len(found), maxListedFindings))
	for _, f := range found[:min(len(found), maxListedFindings)] {
		names = append(names, f.String())
	}
	s := strings.Join(names, ", ")
	if len(found) > maxListedFindings {
		s += fmt.Sprintf(" and %d more", len(found)-maxListedFindings)
	}
	return s
}

// readScannable reads a regular text file of at most maxScanBytes; ok is
// false for deleted, oversized, binary or non-regular files.
func readScannable(path string) (content []byte, ok bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxScanBytes {
		return nil, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	content, err = io.ReadAll(io.LimitReader(f, maxScanBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(content) > maxScanBytes || bytes.IndexByte(content, 0) >= 0 {
		return nil, false, nil
	}
	return content, true, nil
}
