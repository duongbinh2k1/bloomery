package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Commit trailers (ADR 0012).
const (
	TrailerTask    = "Bloomery-Task"
	TrailerRun     = "Bloomery-Run"
	TrailerNode    = "Bloomery-Node"
	TrailerOutputs = "Bloomery-Outputs"
	// maxTrailerOutputs bounds outputs carried in the commit message, which
	// is how a re-leased task recovers them without re-running the agent.
	maxTrailerOutputs = 8 << 10
	outputsPath       = ".bloomery/outputs.json"
)

// gitCmd runs git on the host. Hooks, fsmonitor and user or system config
// are disabled: the workspace is written by an untrusted agent, and git must
// not execute anything it put there.
type gitCmd struct {
	env []string
}

// newGit authenticates git with token as the password of gitUser (empty:
// scm.DefaultGitUser, for servers that send none).
func newGit(authorName, authorEmail, token, gitUser string) gitCmd {
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.TempDir(), "LANG=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=" + authorName, "GIT_AUTHOR_EMAIL=" + authorEmail,
		"GIT_COMMITTER_NAME=" + authorName, "GIT_COMMITTER_EMAIL=" + authorEmail,
	}
	if token != "" {
		// Through the environment, not argv, so it never shows in ps. The
		// SCM provider names the user (scm.Token.GitUser): Bitbucket
		// Cloud access tokens need x-token-auth, GitLab and GitHub accept
		// oauth2 (ADR 0061).
		if gitUser == "" {
			gitUser = scm.DefaultGitUser
		}
		basic := base64.StdEncoding.EncodeToString([]byte(gitUser + ":" + token))
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+basic)
	}
	return gitCmd{env: env}
}

// with returns a copy of g with more environment.
func (g gitCmd) with(env ...string) gitCmd {
	return gitCmd{env: append(slices.Clip(g.env), env...)}
}

func (g gitCmd) run(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := g.raw(ctx, dir, args...)
	return strings.TrimSpace(out), err
}

// raw is run without trimming the output.
func (g gitCmd) raw(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "safe.directory=*"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = g.env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// mirror keeps a bare mirror of url under cacheDir, so task clones fetch
// only new objects (git clone --reference).
func (g gitCmd) mirror(ctx context.Context, cacheDir, url string) (string, error) {
	sum := sha256.Sum256([]byte(url))
	dir := filepath.Join(cacheDir, "repos", hex.EncodeToString(sum[:8])+".git")
	if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
		return "", fmt.Errorf("cache dir: %w", err)
	}
	unlock, err := flock(dir + ".lock")
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if _, err := g.run(ctx, filepath.Dir(dir), "clone", "--mirror", "--quiet", url, dir); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
		return dir, nil
	}
	if _, err := g.run(ctx, dir, "fetch", "--prune", "--quiet", "origin"); err != nil {
		return "", err
	}
	return dir, nil
}

func flock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // path is under the runner's cache dir
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { //nolint:gosec // fd fits in int
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // fd fits in int
		_ = f.Close()
	}, nil
}

// workspace is a task checkout. The work tree (Dir) is mounted into the
// sandbox; the git directory (GitDir) is a sibling that is never mounted, so
// the agent cannot plant hooks or rewrite history.
type workspace struct {
	git     gitCmd
	Dir     string
	GitDir  string
	PushRef string
	Base    string // the commit the task started from
}

// prepareWorkspace clones the repository and checks out the push branch at
// its current tip (if a previous node pushed) or at the run's base commit.
func prepareWorkspace(ctx context.Context, g gitCmd, root, url, mirror, baseCommit, baseRef, pushRef string) (*workspace, error) {
	w := &workspace{git: g, Dir: filepath.Join(root, "ws"), GitDir: filepath.Join(root, "git"), PushRef: pushRef}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	args := []string{"clone", "--quiet", "--no-checkout", "--separate-git-dir", w.GitDir}
	if mirror != "" {
		args = append(args, "--reference", mirror)
	}
	if _, err := g.run(ctx, root, append(args, url, w.Dir)...); err != nil {
		return nil, err
	}
	// Host git always names the git dir; drop the pointer file from the tree.
	if err := os.Remove(filepath.Join(w.Dir, ".git")); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	start := baseCommit
	if baseRef != "" {
		if sha, err := w.rev(ctx, "refs/remotes/origin/"+baseRef); err == nil {
			start = sha
		}
	}
	if start == "" {
		return nil, errors.New("workspace: the JobSpec has no base commit")
	}
	if _, err := w.g(ctx, "checkout", "--quiet", "-B", pushRef, start); err != nil {
		return nil, err
	}
	w.Base = start
	return w, nil
}

func (w *workspace) g(ctx context.Context, args ...string) (string, error) {
	return w.git.run(ctx, w.Dir, append([]string{"--git-dir", w.GitDir, "--work-tree", w.Dir}, args...)...)
}

func (w *workspace) rev(ctx context.Context, ref string) (string, error) {
	return w.g(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
}

// previous finds this task's commit at the tip of the remote push branch:
// a previous lease pushed it and then lost the lease before completing.
func (w *workspace) previous(ctx context.Context, taskID string) (string, map[string]any, bool, error) {
	tip, err := w.rev(ctx, "refs/remotes/origin/"+w.PushRef)
	if err != nil {
		return "", nil, false, nil //nolint:nilerr // the branch does not exist yet
	}
	msg, err := w.g(ctx, "log", "-1", "--format=%B", tip)
	if err != nil {
		return "", nil, false, err
	}
	tr := trailers(msg)
	if tr[TrailerTask] != taskID {
		return "", nil, false, nil
	}
	var outputs map[string]any
	if enc := tr[TrailerOutputs]; enc != "" {
		raw, err := base64.RawURLEncoding.DecodeString(enc)
		if err == nil {
			_ = json.Unmarshal(raw, &outputs)
		}
	}
	return tip, outputs, true, nil
}

// tracked lists the files of the checkout git tracks.
func (w *workspace) tracked(ctx context.Context) ([]string, error) {
	out, err := w.git.raw(ctx, w.Dir, "--git-dir", w.GitDir, "--work-tree", w.Dir, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// changed lists paths changed in the work tree since HEAD (the task's
// start), untracked files included.
func (w *workspace) changed(ctx context.Context) ([]string, error) {
	out, err := w.git.raw(ctx, w.Dir, "--git-dir", w.GitDir, "--work-tree", w.Dir,
		"status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range strings.Split(out, "\x00") {
		if len(e) > 3 {
			paths = append(paths, e[3:])
		}
	}
	return paths, nil
}

func trailers(msg string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(msg, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if ok && strings.HasPrefix(k, "Bloomery-") {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

// commitInfo is what goes in the commit message.
type commitInfo struct {
	TaskID, RunID, NodeKey string
	Outputs                map[string]any
}

// commitAndPush commits and pushes (see commit and push).
func (w *workspace) commitAndPush(ctx context.Context, ci commitInfo) (string, bool, error) {
	head, changed, err := w.commit(ctx, ci)
	if err != nil {
		return "", false, err
	}
	if err := w.push(ctx); err != nil {
		return "", false, err
	}
	return head, changed, nil
}

// commit commits every change except the outputs file, the knowledge
// passages and the harness state directory. It returns HEAD and whether a
// commit was made.
func (w *workspace) commit(ctx context.Context, ci commitInfo) (string, bool, error) {
	if err := w.stage(ctx); err != nil {
		return "", false, err
	}
	changed := false
	if _, err := w.g(ctx, "diff", "--cached", "--quiet"); err != nil {
		changed = true // exit 1: staged changes
	}
	if changed {
		msg := fmt.Sprintf("bloomery: %s\n\n%s: %s\n%s: %s\n%s: %s\n", ci.NodeKey,
			TrailerTask, ci.TaskID, TrailerRun, ci.RunID, TrailerNode, ci.NodeKey)
		if raw, err := json.Marshal(ci.Outputs); err == nil && len(ci.Outputs) > 0 && len(raw) <= maxTrailerOutputs {
			msg += TrailerOutputs + ": " + base64.RawURLEncoding.EncodeToString(raw) + "\n"
		}
		if _, err := w.g(ctx, "commit", "--quiet", "--no-verify", "-m", msg); err != nil {
			return "", false, err
		}
	}
	head, err := w.rev(ctx, "HEAD")
	if err != nil {
		return "", false, err
	}
	return head, changed, nil
}

// push pushes HEAD to the push branch, even without a commit, so the run
// branch exists for later nodes and merge requests. Never forced: a moved
// branch fails the task.
func (w *workspace) push(ctx context.Context) error {
	_, err := w.g(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/"+w.PushRef)
	return err
}

// checkout writes commit's tracked files to dir, a new work tree of the
// same repository: no untracked or ignored files, nothing the agent left
// outside the commit (ADR 0051).
func (w *workspace) checkout(ctx context.Context, commit, dir string) error {
	_, err := w.g(ctx, "worktree", "add", "--quiet", "--detach", dir, commit)
	return err
}

// stage stages the work tree for a commit, leaving out the files the
// runner and the harness write for themselves.
func (w *workspace) stage(ctx context.Context) error {
	for _, args := range stageCmds() {
		if _, err := w.g(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// uncommittedPaths are the files and directories the runner and the
// harness write in the work tree for themselves: never staged, so never
// part of the agent's change.
var uncommittedPaths = []string{outputsPath, knowledgePath, lessonsPath, harness.StateDir}

// stageCmds are the git commands that stage the work tree: everything git
// would add, then uncommittedPaths back to HEAD (unstaged when new). Not
// `:(exclude)` pathspecs: git fails an add whose pathspec names an ignored
// path, and a repository may ignore .bloomery (python-tabulate's `.*`).
// The reset also undoes a .gitignore negation that would bring them back
// (ADR 0078).
func stageCmds() [][]string {
	return [][]string{
		{"add", "--all", "--", "."},
		append([]string{"reset", "--quiet", "--"}, uncommittedPaths...),
	}
}

// uncommitted reports whether a work tree path (slash-separated, relative)
// is one of uncommittedPaths or inside one of them.
func uncommitted(p string) bool {
	for _, u := range uncommittedPaths {
		if p == u || strings.HasPrefix(p, u+"/") {
			return true
		}
	}
	return false
}

// snapshot returns the tree the work tree would commit now, staged through
// a scratch index: the task's index is not touched.
func (w *workspace) snapshot(ctx context.Context) (string, error) {
	idx := filepath.Join(filepath.Dir(w.GitDir), "snapshot.index")
	defer func() { _ = os.Remove(idx) }()
	g := w.git.with("GIT_INDEX_FILE=" + idx)
	dir := []string{"--git-dir", w.GitDir, "--work-tree", w.Dir}
	if _, err := g.run(ctx, w.Dir, append(dir, "read-tree", "HEAD")...); err != nil {
		return "", err
	}
	for _, args := range stageCmds() {
		if _, err := g.run(ctx, w.Dir, append(dir, args...)...); err != nil {
			return "", err
		}
	}
	return g.run(ctx, w.Dir, append(dir, "write-tree")...)
}

// restore puts the work tree back to tree t, the index untouched: files
// added since t are removed, files changed or removed come back. Ignored
// files are left alone, as they are never committed. It returns the paths
// it put back.
func (w *workspace) restore(ctx context.Context, t string) ([]string, error) {
	now, err := w.snapshot(ctx)
	if err != nil || now == t {
		return nil, err
	}
	out, err := w.git.raw(ctx, w.Dir, "--git-dir", w.GitDir, "diff", "--name-status", "-z", "--no-renames", t, now)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	var added, back, paths []string
	for i := 0; i+1 < len(fields); i += 2 {
		status, path := fields[i], fields[i+1]
		paths = append(paths, path)
		if status == "A" {
			added = append(added, path)
		} else {
			back = append(back, path)
		}
	}
	// Through an os.Root: a sandbox could swap a directory for a symlink
	// out of the work tree.
	root, err := os.OpenRoot(w.Dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	for _, p := range added {
		if err := root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("remove %s: %w", p, err)
		}
	}
	if len(back) > 0 {
		if _, err := w.g(ctx, append([]string{"restore", "--source", t, "--worktree", "--"}, back...)...); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

// tree stages the work tree and returns its tree id; during a merge this
// marks the conflicted files resolved, markers and all.
func (w *workspace) tree(ctx context.Context) (string, error) {
	if err := w.stage(ctx); err != nil {
		return "", err
	}
	return w.g(ctx, "write-tree")
}

// changedSince lists the paths whose content differs from tree t.
func (w *workspace) changedSince(ctx context.Context, t string) ([]string, error) {
	now, err := w.tree(ctx)
	if err != nil {
		return nil, err
	}
	out, err := w.g(ctx, "diff", "--name-only", "-z", "--no-renames", t, now)
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), nil
}

// maxTaskCommits bounds the walk back over this task's commits: an
// integrate task makes one merge commit per foreach item.
const maxTaskCommits = 1000

// taskChanges is what this task's commits changed (ADR 0046): from the
// parent of the oldest first-parent commit carrying the task's trailer up
// to head. It covers an agent or script commit, an integrate task's merge
// commits and a commit a previous lease pushed. git runs outside the
// sandbox, on the task's own git directory.
func (w *workspace) taskChanges(ctx context.Context, taskID, head string) (*evidence.Changes, error) {
	empty := &evidence.Changes{Files: []string{}}
	if head == "" {
		return empty, nil
	}
	log, err := w.g(ctx, "log", "--first-parent", "-n", strconv.Itoa(maxTaskCommits), "--format=%H%x1f%B%x1e", head)
	if err != nil {
		return nil, fmt.Errorf("list commits: %w", err)
	}
	oldest := ""
	for _, rec := range strings.Split(log, "\x1e") {
		sha, msg, ok := strings.Cut(strings.TrimLeft(rec, "\n"), "\x1f")
		if !ok || trailers(msg)[TrailerTask] != taskID {
			break
		}
		oldest = sha
	}
	if oldest == "" {
		return empty, nil // the task committed nothing
	}
	base, err := w.rev(ctx, oldest+"^1")
	if err != nil {
		return nil, fmt.Errorf("parent of %s: %w", oldest, err)
	}
	out, err := w.g(ctx, "diff", "--numstat", "-z", "--no-renames", base, head)
	if err != nil {
		return nil, fmt.Errorf("diff %s..%s: %w", base, head, err)
	}
	return parseNumstat(out), nil
}

// parseNumstat reads `git diff --numstat -z`: "added\tdeleted\tpath\x00"
// per file, "-" for the counts of a binary file.
func parseNumstat(out string) *evidence.Changes {
	c := &evidence.Changes{Files: []string{}}
	for _, rec := range strings.Split(out, "\x00") {
		added, rest, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		deleted, path, ok := strings.Cut(rest, "\t")
		if !ok || path == "" {
			continue
		}
		a, _ := strconv.ParseInt(added, 10, 64)
		d, _ := strconv.ParseInt(deleted, 10, 64)
		c.Added, c.Deleted = c.Added+a, c.Deleted+d
		c.Files = append(c.Files, path)
	}
	slices.Sort(c.Files)
	c.FileCount = len(c.Files)
	if len(c.Files) > evidence.MaxChangedFiles {
		c.Files, c.Truncated = c.Files[:evidence.MaxChangedFiles], true
	}
	return c
}
