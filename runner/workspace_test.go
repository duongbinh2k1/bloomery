package runner

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

func TestGitTokenAuth(t *testing.T) {
	g := newGit("a", "a@x", "glpat-x", "")
	require.Contains(t, g.env, "GIT_CONFIG_VALUE_0=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("oauth2:glpat-x")),
		"a server that names no user: oauth2")
	g = newGit("a", "a@x", "bb-x", "x-token-auth")
	require.Contains(t, g.env, "GIT_CONFIG_VALUE_0=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("x-token-auth:bb-x")),
		"the user the SCM provider names (ADR 0061)")
	require.NotContains(t, strings.Join(newGit("a", "a@x", "", "x-token-auth").env, " "), "Authorization", "no token, no header")
}

// The task's git uses the lease's token under the user the server names.
func TestExecutionGitFromLease(t *testing.T) {
	x := &execution{r: &Runner{}, lease: &bloomeryv1.Lease{Credentials: &bloomeryv1.Credentials{ScmToken: "bb-x", ScmTokenUser: "x-token-auth"}}}
	require.Contains(t, x.git().env, "GIT_CONFIG_VALUE_0=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("x-token-auth:bb-x")))
}

func TestRetryTransient(t *testing.T) {
	calls := 0
	err := retryTransient(t.Context(), slog.New(slog.DiscardHandler), "x", func() error {
		calls++
		if calls < 3 {
			return connect.NewError(connect.CodeUnavailable, errors.New("server restarting"))
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 3, calls, "unavailable is retried")

	calls = 0
	err = retryTransient(t.Context(), slog.New(slog.DiscardHandler), "x", func() error {
		calls++
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("lease lost"))
	})
	require.Error(t, err)
	require.Equal(t, 1, calls, "a lost lease is not retried")
}

func TestParseNumstat(t *testing.T) {
	c := parseNumstat("3\t1\tb.go\x00-\t-\tlogo.png\x0010\t0\ta dir/x.go\x00")
	require.Equal(t, &evidence.Changes{Files: []string{"a dir/x.go", "b.go", "logo.png"}, FileCount: 3, Added: 13, Deleted: 1}, c,
		"sorted; binary files count no lines")

	var b strings.Builder
	for i := range evidence.MaxChangedFiles + 5 {
		fmt.Fprintf(&b, "1\t0\tf%05d\x00", i)
	}
	c = parseNumstat(b.String())
	require.Len(t, c.Files, evidence.MaxChangedFiles)
	require.True(t, c.Truncated)
	require.Equal(t, evidence.MaxChangedFiles+5, c.FileCount)
	require.Equal(t, int64(evidence.MaxChangedFiles+5), c.Added, "lines count every file, listed or not")
}

// A repository may ignore what the runner writes under .bloomery
// (python-tabulate ignores `.*`), or re-include it with a negation: the
// agent's change is still staged, and the runner's files never are.
func TestStageWhateverTheRepositoryIgnores(t *testing.T) {
	for name, gitignore := range map[string]string{
		"ignores dotfiles":   ".*\n",
		"re-includes them":   "!.bloomery/\n!.bloomery/**\n",
		"ignores everything": "*\n!feature.txt\n!.gitignore\n",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			repo, base := bareWith(t, map[string]string{".gitignore": gitignore})
			g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
			mirror, err := g.mirror(ctx, t.TempDir(), repo)
			require.NoError(t, err)
			ws, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "t"), repo, mirror, base, "b", "b")
			require.NoError(t, err)
			for p, c := range map[string]string{"feature.txt": "x", outputsPath: "{}", harness.StateDir + "/home/s.json": "{}"} {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(ws.Dir, p)), 0o750))
				require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, p), []byte(c), 0o600))
			}
			before, err := ws.snapshot(ctx)
			require.NoError(t, err)
			sha, changed, err := ws.commitAndPush(ctx, commitInfo{TaskID: "t", NodeKey: "n"})
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, "feature.txt", gitT(t, repo, "show", "--name-only", "--format=", sha))
			require.Equal(t, gitT(t, repo, "rev-parse", sha+"^{tree}"), before, "the snapshot is the commit's tree")
		})
	}
}

// bareWith is bare with files in the first commit.
func bareWith(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	b := filepath.Join(dir, "code.git")
	gitT(t, dir, "init", "--bare", "-b", "main", b)
	w := filepath.Join(dir, "w")
	gitT(t, dir, "clone", b, w)
	for p, c := range files {
		require.NoError(t, os.WriteFile(filepath.Join(w, p), []byte(c), 0o600))
	}
	gitT(t, w, "add", "--force", ".")
	gitT(t, w, "commit", "-m", "init")
	gitT(t, w, "push", "origin", "HEAD:main")
	return b, gitT(t, w, "rev-parse", "HEAD")
}
