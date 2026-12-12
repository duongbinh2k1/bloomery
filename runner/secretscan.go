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
	"slices"
	"strings"
	"sync"

	"github.com/betterleaks/betterleaks/detect"
	"github.com/betterleaks/betterleaks/sources"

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

// secretScanner finds secrets in files. Findings must never hold the
// secret or the matched text.
type secretScanner interface {
	scan(ctx context.Context, files []scanFile) ([]secretFinding, error)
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
		out = append(out, secretFinding{Path: res.Finding.Attr(sources.AttrPath), Line: res.Finding.StartLine, Rule: res.Finding.RuleID})
	}
	return out, nil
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
	var files []scanFile
	for _, p := range changed {
		if p == harness.StateDir || strings.HasPrefix(p, harness.StateDir+"/") ||
			slices.ContainsFunc(allow, func(g string) bool { return matchGlob(g, p) }) {
			continue
		}
		content, ok, err := readScannable(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			return fail("workspace_failed", "secret scan: read %s: %v", p, err)
		}
		if ok {
			files = append(files, scanFile{Path: p, Content: content})
		}
	}
	found, err := x.r.secrets.scan(ctx, files)
	if err != nil {
		return fail("runner_error", "secret scan: %v", err)
	}
	if len(found) == 0 {
		x.secretScan = checkPassed
		x.system(ctx, "secret scan passed (%d file(s))", len(files))
		return nil
	}
	x.secretScan = checkFailed
	names := make([]string, len(found))
	for i, f := range found {
		names[i] = f.String()
	}
	return fail("secret_detected", "the change contains %d likely secret(s); nothing was pushed. Remove them, or list fixture paths in the project's verify.secretAllow: %s",
		len(found), strings.Join(names, ", "))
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
