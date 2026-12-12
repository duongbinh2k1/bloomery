package gcp

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
	"github.com/duongbinh2k1/bloomery/plugins/secrets-gcp/gcptest"
)

func newStore(t *testing.T, fake *gcptest.Server, c Config) *Store {
	t.Helper()
	fake.UseCredentialsFile(t)
	c.Endpoint = fake.URL
	s, err := New(t.Context(), c)
	require.NoError(t, err)
	return s
}

func newFake(t *testing.T) *gcptest.Server {
	t.Helper()
	fake := gcptest.New("meta-project")
	t.Cleanup(fake.Close)
	return fake
}

func TestVersionSelection(t *testing.T) {
	fake := newFake(t)
	const db = "projects/acme/secrets/db"
	fake.Add(db, `{"password":"p1"}`)
	fake.Add(db, `{"password":"p2"}`)
	fake.Add(db, `{"password":"p3"}`)
	fake.Alias(db, "stable", 2)
	fake.Add("projects/acme/locations/europe-west1/secrets/db", `{"password":"eu"}`)
	s := newStore(t, fake, Config{Project: "acme"})

	for path, want := range map[string]struct{ value, version string }{
		"db":                 {"p3", "3"},
		"db/versions/latest": {"p3", "3"},
		"db/versions/1":      {"p1", "1"},
		"db/versions/stable": {"p2", "2"},
		db:                   {"p3", "3"},
		db + "/versions/2":   {"p2", "2"},
		"/" + db + "/":       {"p3", "3"},
		"projects/acme/locations/europe-west1/secrets/db": {"eu", "1"},
	} {
		got, err := s.Get(t.Context(), path, "password")
		require.NoError(t, err, path)
		require.Equal(t, want.value, got.Value, path)
		require.Equal(t, want.version, got.Version, path)
		require.True(t, got.ExpiresAt.IsZero())
	}
	_, err := s.Get(t.Context(), "db/versions/9", "password")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	_, err = s.Get(t.Context(), "db/versions/nope", "password")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	for _, p := range []string{"", "projects/acme/db", "projects/acme/secrets/db/versions", "projects/acme/topics/db",
		"projects/acme/secrets/../x", "db?alt=media", "db/versions/1:access", "projects/a/locations/l/x/secrets/s",
		"projects/acme/secrets/d%2Fb"} {
		_, err := s.Get(t.Context(), p, "")
		require.Error(t, err, p)
		require.NotErrorIs(t, err, secrets.ErrNotFound, p)
	}
}

func TestKeyExtraction(t *testing.T) {
	fake := newFake(t)
	fake.Add("projects/acme/secrets/plain", "tok\n")
	fake.Add("projects/acme/secrets/json", `{"token":"t1","n":1}`)
	s := newStore(t, fake, Config{Project: "acme"})

	got, err := s.Get(t.Context(), "plain", "")
	require.NoError(t, err)
	require.Equal(t, "tok\n", got.Value, "no key: the payload exactly")
	got, err = s.Get(t.Context(), "json", "token")
	require.NoError(t, err)
	require.Equal(t, "t1", got.Value)
	_, err = s.Get(t.Context(), "json", "missing")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	_, err = s.Get(t.Context(), "json", "n")
	require.ErrorContains(t, err, "not a string")
	_, err = s.Get(t.Context(), "plain", "token")
	require.ErrorContains(t, err, "needs a JSON object")

	fake.CorruptChecksum = true
	_, err = s.Get(t.Context(), "plain", "")
	require.ErrorContains(t, err, "CRC32C")
}

func TestErrorMapping(t *testing.T) {
	fake := newFake(t)
	fake.Add("projects/acme/secrets/denied", "v")
	s := newStore(t, fake, Config{Project: "acme"})
	_, err := s.Get(t.Context(), "missing", "")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	require.ErrorContains(t, err, "NOT_FOUND")
	_, err = s.Get(t.Context(), "denied", "")
	require.ErrorIs(t, err, secrets.ErrForbidden)
	require.ErrorContains(t, err, "PERMISSION_DENIED")

	fake.RevokeTokens()
	_, err = s.Get(t.Context(), "denied", "")
	require.ErrorIs(t, err, secrets.ErrForbidden, "a refused token is forbidden")
	require.ErrorContains(t, err, "UNAUTHENTICATED")
}

func TestCredentials(t *testing.T) {
	fake := newFake(t)
	fake.Add("projects/meta-project/secrets/db", "v1")

	fake.UseMetadataServer(t)
	s, err := New(t.Context(), Config{Endpoint: fake.URL})
	require.NoError(t, err)
	got, err := s.Get(t.Context(), "db", "")
	require.NoError(t, err, "the metadata server's project completes short paths")
	require.Equal(t, "v1", got.Value)
	require.Equal(t, 1, fake.Issued(), "a token is reused while it is valid")

	fake.TokenTTL = 1 // expires within oauth2's refresh margin
	fake.UseCredentialsFile(t)
	s, err = New(t.Context(), Config{Endpoint: fake.URL, Project: "meta-project"})
	require.NoError(t, err)
	_, err = s.Get(t.Context(), "db", "")
	require.NoError(t, err)
	require.Equal(t, 3, fake.Issued(), "a token about to expire is replaced")

	ctx, cancel := context.WithCancel(t.Context())
	s, err = New(ctx, Config{Endpoint: fake.URL, Project: "meta-project"})
	require.NoError(t, err)
	cancel()
	_, err = s.Get(t.Context(), "db", "")
	require.NoError(t, err, "tokens are refreshed after the start-up context ends")
	require.Equal(t, 5, fake.Issued())

	fake.DenyTokens = true
	_, err = New(t.Context(), Config{Endpoint: fake.URL})
	require.ErrorContains(t, err, "invalid_grant", "a credential that yields no token fails the store at start-up")
	fake.DenyTokens = false

	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/nonexistent/adc.json")
	_, err = New(t.Context(), Config{Endpoint: fake.URL})
	require.ErrorContains(t, err, "credentials")

	fake.UseCredentialsFile(t)
	s, err = New(t.Context(), Config{Endpoint: fake.URL})
	require.NoError(t, err)
	_, err = s.Get(t.Context(), "db", "")
	require.ErrorContains(t, err, "needs projects/<p>/ or the store's project", "a credentials file without a project")
}

func TestConfig(t *testing.T) {
	fake := newFake(t)
	fake.UseCredentialsFile(t)
	for name, tc := range map[string]struct {
		cfg  Config
		want string
	}{
		"bad endpoint": {Config{Endpoint: "secretmanager.internal"}, "http(s) URL"},
		"bad project":  {Config{Project: "a/b"}, "not a project id"},
		"bad timeout":  {Config{Timeout: "x"}, "positive duration"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(t.Context(), tc.cfg)
			require.ErrorContains(t, err, tc.want)
		})
	}
	s := newStore(t, fake, Config{})
	require.Equal(t, Name, s.Info().Name)
	s, err := New(t.Context(), Config{})
	require.NoError(t, err)
	require.Equal(t, DefaultEndpoint, s.endpoint.String())
}

// TestValuesStayOutOfLogsAndErrors reads secrets down every error path
// that has the value in hand and checks it is never logged or quoted.
func TestValuesStayOutOfLogsAndErrors(t *testing.T) {
	const value = "s3cr3t-value-7f9a"
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	fake := newFake(t)
	fake.Add("projects/acme/secrets/plain", value)
	fake.Add("projects/acme/secrets/json", `{"n":1,"password":"`+value+`"}`)
	s := newStore(t, fake, Config{Project: "acme"})
	got, err := s.Get(t.Context(), "json", "password")
	require.NoError(t, err)
	require.Equal(t, value, got.Value)
	for _, k := range []string{"token", "missing", "n"} {
		for _, p := range []string{"plain", "json"} {
			_, err := s.Get(t.Context(), p, k)
			require.Error(t, err)
			require.NotContains(t, err.Error(), value)
		}
	}
	fake.CorruptChecksum = true
	_, err = s.Get(t.Context(), "plain", "")
	require.Error(t, err)
	require.NotContains(t, err.Error(), value)
	require.NotContains(t, logs.String(), value)
}
