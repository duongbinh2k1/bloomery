package secrets

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

// fakeStore is a store tests drive: values by path, a failure switch and
// a read counter.
type fakeStore struct {
	mu     sync.Mutex
	values map[string]secrets.Secret
	fail   error
	reads  atomic.Int32
}

func (f *fakeStore) Info() secrets.Info { return secrets.Info{Name: "fake"} }

func (f *fakeStore) Get(_ context.Context, path, key string) (secrets.Secret, error) {
	f.reads.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return secrets.Secret{}, f.fail
	}
	s, ok := f.values[path+"#"+key]
	if !ok {
		return secrets.Secret{}, secrets.ErrNotFound
	}
	return s, nil
}

func (f *fakeStore) set(path string, s secrets.Secret, fail error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.Value != "" {
		f.values[path] = s
	}
	f.fail = fail
}

var current = &fakeStore{values: map[string]secrets.Secret{}}

func init() {
	secrets.Builtins.Register("fake-test", func(context.Context, plugin.Config, plugin.Host) (secrets.Store, error) {
		return current, nil
	})
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func setup(t *testing.T, values map[string]Ref, start time.Time, initial map[string]secrets.Secret) (*Resolver, *fakeStore, *clock) {
	t.Helper()
	if initial == nil {
		initial = map[string]secrets.Secret{"kv/github#token": {Value: "t1", Version: "1"}}
	}
	current = &fakeStore{values: initial}
	c := &clock{t: start}
	r, err := newResolver(t.Context(), Config{Refresh: time.Minute, MaxStale: 10 * time.Minute,
		Stores: map[string]StoreConfig{"vault": {Plugin: "fake-test"}}, Values: values}, slog.New(slog.DiscardHandler), c.now)
	require.NoError(t, err)
	return r, current, c
}

func TestResolve(t *testing.T) {
	t.Setenv("PLAIN_ENV", "from-env")
	r, store, c := setup(t, map[string]Ref{"GITHUB_TOKEN": {Store: "vault", Path: "kv/github", Key: "token"}}, time.Now(), nil)
	ctx := t.Context()

	v, err := r.Secret(ctx, "PLAIN_ENV")
	require.NoError(t, err)
	require.Equal(t, "from-env", v, "an unmapped name is read from the environment")
	_, err = r.Secret(ctx, "UNSET_ENV")
	require.ErrorIs(t, err, plugin.ErrSecretNotSet)

	reads := store.reads.Load()
	v, err = r.Secret(ctx, "GITHUB_TOKEN")
	require.NoError(t, err)
	require.Equal(t, "t1", v)
	require.Equal(t, reads, store.reads.Load(), "read at start-up, cached since")

	store.set("kv/github#token", secrets.Secret{Value: "t2", Version: "2"}, nil)
	c.add(59 * time.Second)
	v, _ = r.Secret(ctx, "GITHUB_TOKEN")
	require.Equal(t, "t1", v, "fresh for refresh")
	c.add(2 * time.Second)
	v, _ = r.Secret(ctx, "GITHUB_TOKEN")
	require.Equal(t, "t2", v, "a rotation is picked up after refresh")
}

func TestStoreFailure(t *testing.T) {
	r, store, c := setup(t, map[string]Ref{"GITHUB_TOKEN": {Store: "vault", Path: "kv/github", Key: "token"}}, time.Now(), nil)
	ctx := t.Context()
	down := errors.New("connection refused")
	store.set("", secrets.Secret{}, down)

	c.add(2 * time.Minute)
	reads := store.reads.Load()
	v, err := r.Secret(ctx, "GITHUB_TOKEN")
	require.NoError(t, err)
	require.Equal(t, "t1", v, "the last value is kept while the store fails")
	_, _ = r.Secret(ctx, "GITHUB_TOKEN")
	require.Equal(t, reads+1, store.reads.Load(), "a failing store is not asked again at once")

	c.add(9 * time.Minute) // 11 minutes since the last good read
	_, err = r.Secret(ctx, "GITHUB_TOKEN")
	require.ErrorIs(t, err, down, "past maxStale the error surfaces")
	require.ErrorContains(t, err, "secret GITHUB_TOKEN from store vault (kv/github)")
	require.NotContains(t, err.Error(), "t1", "values never appear in errors")

	store.set("", secrets.Secret{}, nil)
	c.add(retryAfter)
	v, err = r.Secret(ctx, "GITHUB_TOKEN")
	require.NoError(t, err)
	require.Equal(t, "t1", v, "recovers when the store does")
}

func TestLease(t *testing.T) {
	start := time.Now()
	r, store, c := setup(t, map[string]Ref{"DB_PASSWORD": {Store: "vault", Path: "database/creds/app"}}, start,
		map[string]secrets.Secret{"database/creds/app#": {Value: "p1", ExpiresAt: start.Add(3 * time.Minute)}})
	ctx := t.Context()
	v, err := r.Secret(ctx, "DB_PASSWORD")
	require.NoError(t, err)
	require.Equal(t, "p1", v)

	store.set("database/creds/app#", secrets.Secret{Value: "p2", ExpiresAt: start.Add(10 * time.Minute)}, nil)
	c.add(30 * time.Second)
	v, _ = r.Secret(ctx, "DB_PASSWORD")
	require.Equal(t, "p1", v)
	c.add(90 * time.Second) // two minutes in: refresh says read again anyway
	v, _ = r.Secret(ctx, "DB_PASSWORD")
	require.Equal(t, "p2", v)

	store.set("", secrets.Secret{}, errors.New("sealed"))
	c.add(7*time.Minute + 30*time.Second) // past refresh and inside the last minute of the lease
	v, err = r.Secret(ctx, "DB_PASSWORD")
	require.NoError(t, err)
	require.Equal(t, "p2", v, "a leased value is used until its lease ends")
	c.add(time.Minute)
	_, err = r.Secret(ctx, "DB_PASSWORD")
	require.ErrorContains(t, err, "sealed", "not after it")
}

func TestConcurrentCallersShareARead(t *testing.T) {
	r, store, c := setup(t, map[string]Ref{"GITHUB_TOKEN": {Store: "vault", Path: "kv/github", Key: "token"}}, time.Now(), nil)
	c.add(2 * time.Minute)
	reads := store.reads.Load()
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			v, err := r.Secret(t.Context(), "GITHUB_TOKEN")
			require.NoError(t, err)
			require.Equal(t, "t1", v)
		})
	}
	wg.Wait()
	require.Equal(t, reads+1, store.reads.Load())
}

func TestNewChecksConfig(t *testing.T) {
	current = &fakeStore{values: map[string]secrets.Secret{"kv/a#": {Value: "x"}}}
	stores := map[string]StoreConfig{"vault": {Plugin: "fake-test"}}
	log := slog.New(slog.DiscardHandler)
	for _, tc := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"bad name", Config{Stores: stores, Values: map[string]Ref{"A-B": {Store: "vault", Path: "kv/a"}}}, "not a secret name"},
		{"no store", Config{Stores: stores, Values: map[string]Ref{"A": {Store: "aws", Path: "kv/a"}}}, `no store "aws"`},
		{"no path", Config{Stores: stores, Values: map[string]Ref{"A": {Store: "vault"}}}, "path is required"},
		{"unknown plugin", Config{Stores: map[string]StoreConfig{"x": {Plugin: "nope"}}}, `unknown secrets plugin "nope"`},
		{"missing at start-up", Config{Stores: stores, Values: map[string]Ref{"A": {Store: "vault", Path: "kv/missing"}}}, "secrets: not found"},
		{"short refresh", Config{Refresh: time.Millisecond}, "refresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(t.Context(), tc.cfg, log)
			require.ErrorContains(t, err, tc.want)
		})
	}
	r, err := New(t.Context(), Config{Stores: stores, Values: map[string]Ref{"A": {Store: "vault", Path: "kv/a"}}}, log)
	require.NoError(t, err)
	v, err := r.Host().Secret(t.Context(), "A")
	require.NoError(t, err)
	require.Equal(t, "x", v)
}
