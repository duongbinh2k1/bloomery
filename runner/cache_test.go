package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

// used sets the last use of the cache entry at path.
func used(t *testing.T, path string, at time.Time) {
	t.Helper()
	require.NoError(t, os.Chtimes(path+useLock, at, at))
}

func cacheRunner(t *testing.T, sp sandbox.Provider) *Runner {
	t.Helper()
	return &Runner{cfg: Config{CacheDir: t.TempDir()}, sandbox: sp, log: slog.New(slog.DiscardHandler)}
}

func TestPruneCacheMirrors(t *testing.T) {
	ctx := t.Context()
	r := cacheRunner(t, sandboxprocess.New(sandboxprocess.Config{}))
	repo, base := bare(t)
	g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
	dir := mirrorDir(r.cfg.CacheDir, repo)
	now := time.Now()
	cutoff := now.Add(-DefaultCacheRetention)
	r.pruneCache(ctx, cutoff) // no cache yet

	release, err := useCached(dir)
	require.NoError(t, err)
	_, err = g.mirror(ctx, r.cfg.CacheDir, repo)
	require.NoError(t, err)

	used(t, dir, cutoff.Add(-time.Hour))
	r.pruneCache(ctx, cutoff)
	require.DirExists(t, dir, "a task's checkout borrows its objects, however old the entry is")

	release()
	r.pruneCache(ctx, cutoff)
	require.DirExists(t, dir, "a task that ends counts as a use")

	used(t, dir, cutoff.Add(-time.Hour))
	r.pruneCache(ctx, cutoff)
	require.NoDirExists(t, dir)

	// A runner that died while deleting leaves the rest in the trash.
	left := filepath.Join(r.cfg.CacheDir, trashDir, filepath.Base(dir), "objects")
	require.NoError(t, os.MkdirAll(left, 0o750))
	r.pruneCache(ctx, cutoff)
	require.NoDirExists(t, left)

	// The next task clones it again.
	mirror, err := g.mirror(ctx, r.cfg.CacheDir, repo)
	require.NoError(t, err)
	_, err = prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "t"), repo, mirror, base, "b", "b")
	require.NoError(t, err)
}

// A mirror from a runner before ADR 0081 has no record of its last use: it
// ages from the first time it is seen.
func TestPruneCacheAgesUnknownEntriesFromNow(t *testing.T) {
	r := cacheRunner(t, sandboxprocess.New(sandboxprocess.Config{}))
	dir := filepath.Join(r.cfg.CacheDir, reposDir, "0011223344556677.git")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	cutoff := time.Now().Add(-DefaultCacheRetention)
	r.pruneCache(t.Context(), cutoff)
	require.DirExists(t, dir)
	r.pruneCache(t.Context(), time.Now().Add(time.Hour))
	require.NoDirExists(t, dir)
}

func TestPruneCacheTemplates(t *testing.T) {
	ctx := t.Context()
	b := &builder{Provider: sandboxprocess.New(sandboxprocess.Config{})}
	r := cacheRunner(t, b)
	spec := sandbox.TemplateSpec{Name: "java", Image: "img", Setup: []string{"true"}}
	ref, release, err := r.buildTemplate(ctx, b, spec, nil)
	require.NoError(t, err)
	later := time.Now().Add(time.Hour)

	r.pruneCache(ctx, later)
	require.Empty(t, b.removed, "its sandbox is being created")
	release()

	b.inUse = errors.New("in use by a container")
	r.pruneCache(ctx, later)
	b.inUse = nil
	r.pruneCache(ctx, later)
	require.Equal(t, []sandbox.TemplateRef{ref}, b.removed, "tried again after a failure")
	r.pruneCache(ctx, later)
	require.Len(t, b.removed, 1, "forgotten once removed")
}

// The running runner prunes at start; a negative retention keeps all.
func TestRunPrunesTheCache(t *testing.T) {
	for retention, kept := range map[time.Duration]bool{DefaultCacheRetention: false, -1: true} {
		r := cacheRunner(t, sandboxprocess.New(sandboxprocess.Config{}))
		r.cfg.CacheRetention = retention
		plugins, err := pluginhost.New(nil, pluginhost.Options{CacheDir: t.TempDir()})
		require.NoError(t, err)
		r.plugins = plugins
		dir := filepath.Join(r.cfg.CacheDir, reposDir, "0011223344556677.git")
		release, err := useCached(dir)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		release()
		used(t, dir, time.Now().Add(-2*DefaultCacheRetention))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }() // no capacity: only the pruner runs
		if kept {
			require.NoError(t, <-done, "nothing to run")
			require.DirExists(t, dir)
		} else {
			require.Eventually(t, func() bool { _, err := os.Stat(dir); return errors.Is(err, os.ErrNotExist) }, 10*time.Second, 10*time.Millisecond)
			cancel()
			require.NoError(t, <-done)
		}
		cancel()
	}
}

func TestCacheRetentionConfig(t *testing.T) {
	for d, want := range map[time.Duration]time.Duration{0: DefaultCacheRetention, -1: -1, 48 * time.Hour: 48 * time.Hour} {
		c := baseConfig(t.TempDir())
		c.CacheRetention = d
		got, err := c.withDefaults()
		require.NoError(t, err)
		require.Equal(t, want, got.CacheRetention)
	}
	c := baseConfig(t.TempDir())
	c.CacheRetention = time.Hour
	_, err := c.withDefaults()
	require.ErrorContains(t, err, "cacheRetention 1h0m0s must be at least 24h0m0s")
}

// Two runners share a cacheDir: the second finds the entry it listed gone.
func TestPruneEntryRemovedByAnotherRunner(t *testing.T) {
	entry := filepath.Join(t.TempDir(), "x.git")
	require.NoError(t, os.WriteFile(entry+useLock, nil, 0o600))
	used(t, entry, time.Now().Add(-2*DefaultCacheRetention))
	removed, err := pruneEntry(t.Context(), entry, time.Now().Add(-DefaultCacheRetention), func(context.Context, string) error {
		return errors.New("nothing to remove")
	})
	require.NoError(t, err)
	require.False(t, removed)
}
