package skills

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	bundlepkg "github.com/duongbinh2k1/bloomery/pkg/bundle"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// maxTarBytes bounds an archive of a skill: its files plus a header per
// file and directory.
const maxTarBytes = bundlepkg.MaxBytes + (4*bundlepkg.MaxFiles+4)*512

// errTooLarge is returned when an archive passes maxTarBytes.
var errTooLarge = fmt.Errorf("archive is larger than %d bytes", maxTarBytes)

// fetchGit reads g.Path at g.Commit into memory. git runs with a fresh
// HOME and no system config (no credential helpers of the server's user),
// no prompts, http(s) only and no redirects; credentials travel as an
// extra header set through GIT_CONFIG_* variables, never on the command
// line or in a URL.
func (f *Fetcher) fetchGit(ctx context.Context, g api.GitSource, user, pass string) ([]skill.File, error) {
	dir, err := os.MkdirTemp("", "bloomery-skill-git-*")
	if err != nil {
		return nil, fmt.Errorf("git: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	home, repo := filepath.Join(dir, "home"), filepath.Join(dir, "repo.git")
	if err := os.Mkdir(home, 0o700); err != nil {
		return nil, fmt.Errorf("git: %w", err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home, "LANG=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=http:https", "GIT_LFS_SKIP_SMUDGE=1"}
	if pass != "" {
		if user == "" {
			user = "x-access-token"
		}
		auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http."+g.URL+".extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+auth)
	}
	git := func(out *limitedBuffer, args ...string) error {
		cmd := exec.CommandContext(ctx, f.gitBin, append([]string{"-c", "http.followRedirects=false", "-c", "core.hooksPath=/dev/null"}, args...)...) //nolint:gosec // fixed binary, arguments checked by SkillSource.Check
		cmd.Env = env
		stderr := limitedBuffer{limit: 4 << 10, truncate: true}
		cmd.Stderr = &stderr
		if out != nil {
			cmd.Stdout = out
		}
		if err := cmd.Run(); err != nil {
			if out != nil && out.over {
				return errTooLarge
			}
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
		return nil
	}
	if err := git(nil, "init", "-q", "--bare", repo); err != nil {
		return nil, err
	}
	// The one commit, if the server serves commits by id; else every
	// branch and tag, and the commit must be among them.
	if err := git(nil, "-C", repo, "fetch", "-q", "--no-tags", "--depth=1", "--", g.URL, g.Commit); err != nil {
		if err2 := git(nil, "-C", repo, "fetch", "-q", "--no-tags", "--", g.URL, "+refs/heads/*:refs/fetched/heads/*", "+refs/tags/*:refs/fetched/tags/*"); err2 != nil {
			return nil, errors.Join(err, err2)
		}
	}
	if err := git(nil, "-C", repo, "cat-file", "-e", g.Commit+"^{commit}"); err != nil {
		return nil, fmt.Errorf("commit %s is not in %s", g.Commit, g.URL)
	}
	treeish := g.Commit
	if g.Path != "" {
		treeish += ":" + g.Path
	}
	out := &limitedBuffer{limit: maxTarBytes}
	if err := git(out, "-C", repo, "archive", "--format=tar", treeish); err != nil {
		if errors.Is(err, errTooLarge) {
			return nil, err
		}
		return nil, fmt.Errorf("path %q at %s: %w", g.Path, g.Commit, err)
	}
	return readTar(bytes.NewReader(out.Bytes()), "")
}

// limitedBuffer keeps at most limit bytes and fails writes past it.
type limitedBuffer struct {
	bytes.Buffer
	limit int
	over  bool
	// truncate drops what passes the limit instead of failing (stderr).
	truncate bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		b.over = true
		if b.truncate {
			b.Buffer.Write(p[:max(0, b.limit-b.Len())])
			return len(p), nil
		}
		return 0, errTooLarge
	}
	return b.Buffer.Write(p)
}
