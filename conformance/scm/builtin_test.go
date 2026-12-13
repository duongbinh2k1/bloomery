package scm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
	"github.com/duongbinh2k1/bloomery/plugins/scm-bitbucket/bitbuckettest"
	"github.com/duongbinh2k1/bloomery/plugins/scm-github/githubtest"
	"github.com/duongbinh2k1/bloomery/plugins/scm-gitlab/gitlabtest"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// localFixture builds a bare repository with main and feature branches.
func localFixture(t *testing.T) Fixture {
	dir := t.TempDir()
	bare, work := filepath.Join(dir, "repo.git"), filepath.Join(dir, "work")
	run(t, dir, "init", "--bare", "-b", "main", bare)
	run(t, dir, "clone", bare, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("a"), 0o644))
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "init")
	run(t, work, "push", "origin", "HEAD:main")
	mainSHA := run(t, work, "rev-parse", "HEAD")
	run(t, work, "checkout", "-b", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(work, "b.txt"), []byte("b"), 0o644))
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "feature")
	run(t, work, "push", "origin", "feature")
	return Fixture{Repo: scm.RepoRef{Provider: "local", URL: bare}, MainSHA: mainSHA, FeatureSHA: run(t, work, "rev-parse", "HEAD"),
		GitUser: scm.DefaultGitUser}
}

// gitlabFixture serves the repository from a fake GitLab API.
func gitlabFixture(t *testing.T) (Fixture, plugin.Config) {
	return gitlabFixtureMode("")(t)
}

// gitlabFixtureMode is gitlabFixture with a token mode (service when empty).
func gitlabFixtureMode(mode string) func(*testing.T) (Fixture, plugin.Config) {
	return func(t *testing.T) (Fixture, plugin.Config) {
		t.Setenv("CONFORMANCE_GITLAB_TOKEN", "glpat-test")
		fake := gitlabtest.New("glpat-test")
		t.Cleanup(fake.Close)
		main, feature := strings.Repeat("a", 40), strings.Repeat("b", 40)
		fake.AddProject("acme/app", map[string]string{"main": main, "feature": feature})
		issue := strconv.Itoa(fake.AddIssue("acme/app", "Add search"))
		cfg := plugin.Config{"url": fake.URL, "tokenEnv": "CONFORMANCE_GITLAB_TOKEN"}
		if mode != "" {
			cfg["tokenMode"] = mode
		}
		return Fixture{Repo: scm.RepoRef{Provider: "gitlab", URL: fake.URL + "/acme/app.git"}, MainSHA: main, FeatureSHA: feature,
			Issue: issue, GitUser: scm.DefaultGitUser, RevocableTokens: mode == "projectToken"}, cfg
	}
}

// bitbucketFixture serves the repository from a fake Bitbucket Cloud API.
// Bitbucket has no issues: CommentIssue is not supported.
func bitbucketFixture(t *testing.T) (Fixture, plugin.Config) {
	t.Setenv("CONFORMANCE_BITBUCKET_TOKEN", "bb-test")
	fake := bitbuckettest.New("bb-test")
	t.Cleanup(fake.Close)
	main, feature := strings.Repeat("a", 40), strings.Repeat("b", 40)
	fake.AddRepo("acme/app", map[string]string{"main": main, "feature": feature})
	return Fixture{Repo: scm.RepoRef{Provider: "bitbucket", URL: "https://bitbucket.org/acme/app.git"}, MainSHA: main, FeatureSHA: feature,
			GitUser: "x-token-auth"},
		plugin.Config{"apiURL": fake.URL, "tokenEnv": "CONFORMANCE_BITBUCKET_TOKEN"}
}

// githubFixture serves the repository from a fake GitHub API, with a
// token or, when app is set, through a GitHub App installation.
func githubFixture(app bool) func(*testing.T) (Fixture, plugin.Config) {
	return func(t *testing.T) (Fixture, plugin.Config) {
		main, feature := strings.Repeat("a", 40), strings.Repeat("b", 40)
		cfg := plugin.Config{}
		var fake *githubtest.Server
		if app {
			key, pub := githubtest.AppKey()
			t.Setenv("CONFORMANCE_GITHUB_APP_KEY", key)
			fake = githubtest.New("")
			fake.EnableApp(99, pub)
			fake.Install("acme/app", 1)
			cfg["appId"], cfg["privateKeyEnv"] = 99, "CONFORMANCE_GITHUB_APP_KEY"
		} else {
			t.Setenv("CONFORMANCE_GITHUB_TOKEN", "ghp_test")
			fake = githubtest.New("ghp_test")
			cfg["tokenEnv"] = "CONFORMANCE_GITHUB_TOKEN"
		}
		t.Cleanup(fake.Close)
		fake.AddRepo("acme/app", map[string]string{"main": main, "feature": feature})
		issue := strconv.Itoa(fake.AddIssue("acme/app", "Add search"))
		cfg["apiURL"] = fake.URL
		return Fixture{Repo: scm.RepoRef{Provider: "github", URL: "https://github.com/acme/app.git"}, MainSHA: main, FeatureSHA: feature,
			Issue: issue, GitUser: scm.DefaultGitUser, RevocableTokens: app}, cfg
	}
}

func TestBuiltinProviders(t *testing.T) {
	fixtures := map[string]func(*testing.T) (Fixture, plugin.Config){
		"local":     func(t *testing.T) (Fixture, plugin.Config) { return localFixture(t), nil },
		"gitlab":    gitlabFixture,
		"bitbucket": bitbucketFixture,
		"github":    githubFixture(false),
	}
	for _, name := range scm.Builtins.Names() {
		t.Run(name, func(t *testing.T) {
			fx, ok := fixtures[name]
			require.True(t, ok, "add a conformance fixture for builtin scm %q", name)
			f, cfg := fx(t)
			p, err := scm.Builtins.New(t.Context(), name, cfg, plugin.Host{})
			require.NoError(t, err)
			Run(t, p, f)
			t.Run("over grpc", func(t *testing.T) {
				f, cfg := fx(t)
				Run(t, grpcadapter.Connect(t, func(ctx context.Context, c plugin.Config, host plugin.Host) (scm.Provider, error) {
					return scm.Builtins.New(ctx, name, c, host)
				}, cfg), f)
			})
		})
	}
}

// TestRevocableTokenModes runs the suite with the modes whose tokens are
// revoked when their lease ends (ADR 0070): GitHub App installation tokens
// and GitLab project access tokens, in process and over gRPC.
func TestRevocableTokenModes(t *testing.T) {
	for name, mode := range map[string]struct {
		provider string
		fixture  func(*testing.T) (Fixture, plugin.Config)
	}{
		"github app":           {"github", githubFixture(true)},
		"gitlab project token": {"gitlab", gitlabFixtureMode("projectToken")},
	} {
		t.Run(name, func(t *testing.T) {
			f, cfg := mode.fixture(t)
			p, err := scm.Builtins.New(t.Context(), mode.provider, cfg, plugin.Host{})
			require.NoError(t, err)
			Run(t, p, f)
			t.Run("over grpc", func(t *testing.T) {
				f, cfg := mode.fixture(t)
				Run(t, grpcadapter.Connect(t, func(ctx context.Context, c plugin.Config, host plugin.Host) (scm.Provider, error) {
					return scm.Builtins.New(ctx, mode.provider, c, host)
				}, cfg), f)
			})
		})
	}
}
