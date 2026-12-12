package aws

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
	"github.com/duongbinh2k1/bloomery/plugins/secrets-aws/awstest"
)

var key = awstest.Key{ID: "AKIATEST", Secret: "test-secret-key"}

func newFake(t *testing.T) *awstest.Server {
	t.Helper()
	fake := awstest.New("eu-west-1", key)
	t.Cleanup(fake.Close)
	return fake
}

func TestVersionSelection(t *testing.T) {
	fake := newFake(t)
	v1 := fake.Put("prod/db", `{"user":"app","password":"p1"}`)
	v2 := fake.Put("prod/db", `{"user":"app","password":"p2"}`)
	v3 := fake.Put("prod/db", `{"user":"app","password":"p3"}`)
	fake.Label("prod/db", "AWSPENDING", v3)
	fake.Label("prod/db", "AWSCURRENT", v2) // rotation not finished: v3 is pending
	fake.Label("prod/db", "AWSPREVIOUS", v1)
	awstest.UseKey(t, key)
	s, err := New(t.Context(), Config{Region: "eu-west-1", Endpoint: fake.URL})
	require.NoError(t, err)

	for path, want := range map[string]struct{ value, version string }{
		"prod/db":                          {"p2", v2},
		"prod/db?versionStage=AWSCURRENT":  {"p2", v2},
		"prod/db?versionStage=AWSPREVIOUS": {"p1", v1},
		"prod/db?versionStage=AWSPENDING":  {"p3", v3},
		"prod/db?versionId=" + v1:          {"p1", v1},
		"arn:aws:secretsmanager:eu-west-1:123456789012:secret:prod/db-AbCdEf": {"p2", v2},
	} {
		got, err := s.Get(t.Context(), path, "password")
		require.NoError(t, err, path)
		require.Equal(t, want.value, got.Value, path)
		require.Equal(t, want.version, got.Version, path)
		require.True(t, got.ExpiresAt.IsZero())
	}
	_, err = s.Get(t.Context(), "prod/db?versionStage=NOPE", "password")
	require.ErrorIs(t, err, secrets.ErrNotFound, "an unknown stage is not found")
	_, err = s.Get(t.Context(), "prod/db?versionId=v99", "password")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	for path, want := range map[string]string{
		"":                                   "needs a secret name",
		"prod/db?versionStage=A&versionId=b": "not both",
		"prod/db?stage=A":                    `unknown parameter "stage"`,
		"prod/db?%zz":                        "invalid URL escape",
	} {
		_, err := s.Get(t.Context(), path, "")
		require.ErrorContains(t, err, want, path)
	}
}

func TestKeyExtraction(t *testing.T) {
	fake := newFake(t)
	fake.Put("plain", "just-a-token")
	fake.Put("json", `{"token":"t1","n":1}`)
	fake.PutBinary("bin", `{"cert":"c1"}`)
	awstest.UseKey(t, key)
	s, err := New(t.Context(), Config{Region: "eu-west-1", Endpoint: fake.URL})
	require.NoError(t, err)

	got, err := s.Get(t.Context(), "plain", "")
	require.NoError(t, err)
	require.Equal(t, "just-a-token", got.Value, "no key: the whole SecretString")
	got, err = s.Get(t.Context(), "json", "")
	require.NoError(t, err)
	require.Equal(t, `{"token":"t1","n":1}`, got.Value)
	got, err = s.Get(t.Context(), "json", "token")
	require.NoError(t, err)
	require.Equal(t, "t1", got.Value)
	got, err = s.Get(t.Context(), "bin", "cert")
	require.NoError(t, err)
	require.Equal(t, "c1", got.Value, "SecretBinary is read when there is no SecretString")
	_, err = s.Get(t.Context(), "json", "missing")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	_, err = s.Get(t.Context(), "json", "n")
	require.ErrorContains(t, err, "not a string")
	_, err = s.Get(t.Context(), "plain", "token")
	require.ErrorContains(t, err, "needs a JSON object")
}

func TestErrorMapping(t *testing.T) {
	fake := newFake(t)
	fake.Put("denied/x", "v")
	awstest.UseKey(t, key)
	s, err := New(t.Context(), Config{Region: "eu-west-1", Endpoint: fake.URL})
	require.NoError(t, err)
	_, err = s.Get(t.Context(), "missing", "")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	require.ErrorContains(t, err, "ResourceNotFoundException")
	_, err = s.Get(t.Context(), "denied/x", "")
	require.ErrorIs(t, err, secrets.ErrForbidden)
	require.NotErrorIs(t, err, secrets.ErrNotFound)
}

func TestCredentialErrors(t *testing.T) {
	fake := newFake(t)
	fake.Put("x", "v")
	for name, tc := range map[string]struct {
		key    awstest.Key
		region string
		want   string
	}{
		"unknown key":   {awstest.Key{ID: "AKIAOTHER", Secret: key.Secret}, "eu-west-1", "UnrecognizedClientException"},
		"wrong secret":  {awstest.Key{ID: key.ID, Secret: "wrong"}, "eu-west-1", "signature we calculated does not match"},
		"wrong session": {awstest.Key{ID: key.ID, Secret: key.Secret, SessionToken: "stale"}, "eu-west-1", "UnrecognizedClientException"},
		"wrong region":  {key, "us-east-1", "scoped to eu-west-1"},
	} {
		t.Run(name, func(t *testing.T) {
			awstest.UseKey(t, tc.key)
			s, err := New(t.Context(), Config{Region: tc.region, Endpoint: fake.URL})
			require.NoError(t, err, "keys are only checked by a request")
			_, err = s.Get(t.Context(), "x", "")
			require.ErrorIs(t, err, secrets.ErrForbidden)
			require.ErrorContains(t, err, tc.want)
		})
	}

	awstest.ClearEnv(t)
	t.Setenv("AWS_REGION", "eu-west-1")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", fake.URL+"/pod-identity")
	t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", filepath.Join(t.TempDir(), "missing"))
	_, err := New(t.Context(), Config{Endpoint: fake.URL})
	require.ErrorContains(t, err, "credentials", "credentials that cannot be fetched fail the store at start-up")
}

func TestPodIdentityAndRefresh(t *testing.T) {
	fake := newFake(t)
	fake.Put("prod/db", `{"password":"p1"}`)
	podKey := awstest.Key{ID: "ASIAPOD1", Secret: "pod-secret-1", SessionToken: "session-1"}
	fake.RotateKey(podKey)
	fake.ServePodIdentity("pod-token", podKey)
	tokenFile := filepath.Join(t.TempDir(), "eks-pod-identity-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("pod-token"), 0o600))
	awstest.ClearEnv(t)
	t.Setenv("AWS_REGION", "eu-west-1")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", fake.URL+"/pod-identity")
	t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", tokenFile)

	s, err := New(t.Context(), Config{Endpoint: fake.URL})
	require.NoError(t, err, "the region comes from AWS_REGION")
	got, err := s.Get(t.Context(), "prod/db", "password")
	require.NoError(t, err)
	require.Equal(t, "p1", got.Value)
	require.Equal(t, 1, fake.PodRequests(), "credentials are reused until they expire")

	next := awstest.Key{ID: "ASIAPOD2", Secret: "pod-secret-2", SessionToken: "session-2"}
	fake.RotateKey(next)
	fake.ServePodIdentity("pod-token", next)
	got, err = s.Get(t.Context(), "prod/db", "password")
	require.NoError(t, err, "refused credentials are fetched again and the call retried")
	require.Equal(t, "p1", got.Value)
	require.Equal(t, 2, fake.PodRequests())
}

func TestConfig(t *testing.T) {
	awstest.UseKey(t, key)
	for name, tc := range map[string]struct {
		cfg  Config
		want string
	}{
		"no region":    {Config{}, "region is required"},
		"bad endpoint": {Config{Region: "eu-west-1", Endpoint: "secretsmanager.internal"}, "http(s) URL"},
		"bad timeout":  {Config{Region: "eu-west-1", Timeout: "-1s"}, "positive duration"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(t.Context(), tc.cfg)
			require.ErrorContains(t, err, tc.want)
		})
	}
	s, err := New(t.Context(), Config{Region: "eu-west-1"})
	require.NoError(t, err)
	require.Equal(t, "https://secretsmanager.eu-west-1.amazonaws.com", s.endpoint.String())
	require.Equal(t, Name, s.Info().Name)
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
	fake.Put("plain", value)
	fake.Put("json", `{"n":1,"password":"`+value+`"}`)
	awstest.UseKey(t, key)
	s, err := New(t.Context(), Config{Region: "eu-west-1", Endpoint: fake.URL})
	require.NoError(t, err)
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
	require.NotContains(t, logs.String(), value)
}
