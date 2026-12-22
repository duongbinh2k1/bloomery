package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Cache retention (ADR 0081).
const (
	// DefaultCacheRetention is how long an unused repository mirror or
	// built template is kept.
	DefaultCacheRetention = 30 * 24 * time.Hour
	// MinCacheRetention is the shortest positive retention accepted; a
	// shorter one is likely a typo and would rebuild the cache all day.
	MinCacheRetention = 24 * time.Hour
	// cachePruneInterval is how often a runner prunes.
	cachePruneInterval = time.Hour
)

// Under CacheDir: repos holds one bare mirror per repository, templates one
// file per built sandbox template, holding its sandbox.TemplateRef.
const (
	reposDir     = "repos"
	templatesDir = "templates"
	trashDir     = "trash" // mirrors being deleted
)

// An entry's lock files sit next to it and outlive it: deleting a file
// others may be waiting on would let two of them hold "the" lock.
const (
	writeLock = ".lock" // held while the entry is written
	useLock   = ".use"  // shared by its users; its mtime is the last use
)

// useCached marks the cache entry at path as in use until release, so
// pruneCache leaves it alone. The entry need not exist yet.
func useCached(path string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("cache dir: %w", err)
	}
	unlock, err := flock(path+useLock, syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	touch := func() error { now := time.Now(); return os.Chtimes(path+useLock, now, now) }
	if err := touch(); err != nil {
		unlock()
		return nil, fmt.Errorf("cache entry: %w", err)
	}
	return func() {
		_ = touch() // a long task counts from its end; the start is recorded already
		unlock()
	}, nil
}

// flock takes the lock file at path, creating it; how is LOCK_SH or
// LOCK_EX, with LOCK_NB to fail with EWOULDBLOCK instead of waiting.
func flock(path string, how int) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // path is under the runner's cache dir
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil { //nolint:gosec // fd fits in int
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // fd fits in int
		_ = f.Close()
	}, nil
}

// buildTemplate bakes a template and records it in the cache, so it can be
// removed once unused. The caller releases it when its sandbox exists.
func (r *Runner) buildTemplate(ctx context.Context, tb sandbox.TemplateBuilder, spec sandbox.TemplateSpec, log io.Writer) (sandbox.TemplateRef, func(), error) {
	key, err := json.Marshal([]any{spec.Image, spec.Setup})
	if err != nil {
		return sandbox.TemplateRef{}, nil, fmt.Errorf("template key: %w", err)
	}
	sum := sha256.Sum256(key)
	entry := filepath.Join(r.cfg.CacheDir, templatesDir, hex.EncodeToString(sum[:12]))
	release, err := useCached(entry)
	if err != nil {
		return sandbox.TemplateRef{}, nil, err
	}
	ref, err := tb.BuildTemplate(ctx, spec, log)
	if err != nil {
		release()
		return ref, nil, err
	}
	raw, err := json.Marshal(ref)
	if err == nil {
		err = r.writeEntry(entry, raw)
	}
	if err != nil {
		release()
		return ref, nil, fmt.Errorf("record template: %w", err)
	}
	return ref, release, nil
}

// writeEntry writes a cache file whole or not at all: several tasks may
// record the same template at once.
func (r *Runner) writeEntry(entry string, data []byte) error {
	f, err := os.CreateTemp(r.cfg.CacheDir, "entry-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return os.Rename(f.Name(), entry)
}

// removeTemplate removes the built template recorded at entry.
func removeTemplate(ctx context.Context, tb sandbox.TemplateBuilder, entry string) error {
	raw, err := os.ReadFile(entry) //nolint:gosec // under the runner's cache dir
	if err != nil {
		return err
	}
	var ref sandbox.TemplateRef
	if err := json.Unmarshal(raw, &ref); err != nil {
		return fmt.Errorf("template record: %w", err)
	}
	if err := tb.RemoveTemplate(ctx, ref); err != nil {
		return err
	}
	return os.Remove(entry)
}

// removeMirror deletes a mirror. It is moved to the trash first, so a runner
// that dies halfway never leaves a broken mirror under the repository's
// name; the next prune empties the trash.
func (r *Runner) removeMirror(_ context.Context, dir string) error {
	trash := filepath.Join(r.cfg.CacheDir, trashDir)
	if err := os.MkdirAll(trash, 0o750); err != nil {
		return err
	}
	old := filepath.Join(trash, filepath.Base(dir))
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.Rename(dir, old); err != nil {
		return err
	}
	return os.RemoveAll(old)
}

// pruneCacheLoop prunes at start and then every cachePruneInterval until
// ctx ends; a negative retention keeps everything.
func (r *Runner) pruneCacheLoop(ctx context.Context) {
	if r.cfg.CacheRetention < 0 {
		return
	}
	for ctx.Err() == nil {
		r.pruneCache(ctx, time.Now().Add(-r.cfg.CacheRetention))
		sleep(ctx, cachePruneInterval)
	}
}

// pruneCache removes the mirrors and built templates last used before
// cutoff that no task is using, in this process or another.
func (r *Runner) pruneCache(ctx context.Context, cutoff time.Time) {
	// The trash itself stays: another runner may be moving a mirror into it.
	left, err := filepath.Glob(filepath.Join(r.cfg.CacheDir, trashDir, "*"))
	for _, dir := range left {
		err = errors.Join(err, os.RemoveAll(dir))
	}
	if err != nil {
		r.log.WarnContext(ctx, "prune cache", "dir", trashDir, "error", err)
	}
	r.pruneDir(ctx, reposDir, cutoff, r.removeMirror)
	if tb, ok := r.sandbox.(sandbox.TemplateBuilder); ok {
		r.pruneDir(ctx, templatesDir, cutoff, func(ctx context.Context, entry string) error { return removeTemplate(ctx, tb, entry) })
	}
}

// pruneDir prunes the entries of one cache directory; one that cannot be
// removed is logged and tried again next time.
func (r *Runner) pruneDir(ctx context.Context, name string, cutoff time.Time, remove func(ctx context.Context, entry string) error) {
	dir := filepath.Join(r.cfg.CacheDir, name)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		r.log.WarnContext(ctx, "prune cache", "dir", dir, "error", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), writeLock) || strings.HasSuffix(e.Name(), useLock) {
			continue
		}
		entry := filepath.Join(dir, e.Name())
		removed, err := pruneEntry(ctx, entry, cutoff, remove)
		if err != nil && ctx.Err() == nil {
			r.log.WarnContext(ctx, "prune cache", "entry", entry, "error", err)
		}
		if removed {
			r.log.InfoContext(ctx, "pruned unused cache entry", "entry", entry)
		}
	}
}

// pruneEntry removes entry if it is idle since cutoff. An entry without a
// use lock, from a runner before ADR 0081, gets one and ages from now.
func pruneEntry(ctx context.Context, entry string, cutoff time.Time, remove func(context.Context, string) error) (bool, error) {
	unlock, err := flock(entry+useLock, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil // in use
	}
	if err != nil {
		return false, err
	}
	defer unlock()
	if _, err := os.Lstat(entry); errors.Is(err, os.ErrNotExist) {
		return false, nil // another runner sharing the cache removed it
	}
	info, err := os.Stat(entry + useLock)
	if err != nil {
		return false, err
	}
	if !info.ModTime().Before(cutoff) {
		return false, nil
	}
	if err := remove(ctx, entry); err != nil {
		return false, err
	}
	return true, nil
}
