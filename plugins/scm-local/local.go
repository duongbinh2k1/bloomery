// Package scmlocal is the builtin `local` SCM provider (DESIGN §18.2): git
// repositories on disk, reached through the git CLI. A merge request is a
// JSON record inside the repository's git directory plus a ref
// `refs/merge-requests/<n>/head`, the way GitLab exposes them. Used for
// `bloomery dev`, the demo and e2e tests.
//
// It may only import pkg/.
package scmlocal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Name is the provider's registered name.
const Name = "local"

func init() {
	scm.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (scm.Provider, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c), nil
	})
}

// Config configures the provider.
type Config struct {
	// BaseDir resolves relative repository URLs; empty means the working
	// directory.
	BaseDir string `json:"baseDir,omitempty"`
}

// Provider implements scm.Provider for repositories on disk.
type Provider struct{ cfg Config }

// New returns a provider.
func New(cfg Config) *Provider { return &Provider{cfg: cfg} }

// Info implements scm.Provider.
func (p *Provider) Info() scm.Info { return scm.Info{Name: Name} }

// RepoPath resolves a repository URL (a path, optionally file://) to an
// absolute path.
func (p *Provider) RepoPath(repo scm.RepoRef) (string, error) {
	u := strings.TrimPrefix(repo.URL, "file://")
	if u == "" {
		return "", errors.New("scm local: empty repository url")
	}
	if !filepath.IsAbs(u) {
		base := p.cfg.BaseDir
		if base == "" {
			wd, err := os.Getwd()
			if err != nil {
				return "", fmt.Errorf("scm local: %w", err)
			}
			base = wd
		}
		u = filepath.Join(base, u)
	}
	return filepath.Clean(u), nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func validBranch(ctx context.Context, branch string) error {
	if branch == "" || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("scm local: invalid branch name %q", branch)
	}
	if _, err := exec.CommandContext(ctx, "git", "check-ref-format", "--branch", branch).Output(); err != nil {
		return fmt.Errorf("scm local: invalid branch name %q", branch)
	}
	return nil
}

// GetBranchHead implements scm.Provider.
func (p *Provider) GetBranchHead(ctx context.Context, repo scm.RepoRef, branch string) (string, error) {
	dir, err := p.RepoPath(repo)
	if err != nil {
		return "", err
	}
	if err := validBranch(ctx, branch); err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); err != nil {
		return "", fmt.Errorf("scm local: repository %s: %w", repo.URL, err)
	}
	sha, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		if _, gerr := git(ctx, dir, "rev-parse", "--git-dir"); gerr != nil {
			return "", fmt.Errorf("scm local: %s is not a git repository: %w", repo.URL, gerr)
		}
		return "", fmt.Errorf("%w: %s in %s", scm.ErrBranchNotFound, branch, repo.URL)
	}
	return sha, nil
}

// IssueToken implements scm.Provider: local repositories need no token.
func (p *Provider) IssueToken(_ context.Context, _ scm.RepoRef, scope scm.TokenScope) (scm.Token, error) {
	ttl := scope.TTL
	if ttl == 0 {
		ttl = time.Hour
	}
	return scm.Token{ExpiresAt: time.Now().Add(ttl)}, nil
}

// RevokeToken implements scm.Provider: local tokens have no ID, so there is
// nothing to revoke.
func (p *Provider) RevokeToken(context.Context, scm.RepoRef, string) error { return nil }

// MergeRequest is the record stored for a local merge request.
type MergeRequest struct {
	Number         int       `json:"number"`
	IdempotencyKey string    `json:"idempotencyKey"`
	SourceBranch   string    `json:"sourceBranch"`
	TargetBranch   string    `json:"targetBranch"`
	SourceSHA      string    `json:"sourceSha"`
	Title          string    `json:"title"`
	Description    string    `json:"description"`
	CreatedAt      time.Time `json:"createdAt"`
	Comments       []Comment `json:"comments,omitempty"`
}

// Comment is a merge request comment.
type Comment struct {
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

func (p *Provider) mrDir(ctx context.Context, repo scm.RepoRef) (string, error) {
	return p.stateDir(ctx, repo, "merge-requests")
}

// stateDir is a directory for the provider's records inside the
// repository's git directory, created when missing.
func (p *Provider) stateDir(ctx context.Context, repo scm.RepoRef, name string) (string, error) {
	dir, err := p.RepoPath(repo)
	if err != nil {
		return "", err
	}
	gitDir, err := git(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", fmt.Errorf("scm local: %w", err)
	}
	d := filepath.Join(gitDir, "bloomery", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", fmt.Errorf("scm local: %w", err)
	}
	return d, nil
}

// withLock serializes merge request changes in one repository across
// processes (flock on a lock file).
func withLock(dir string, fn func() error) error {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("scm local: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("scm local: lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// ListMergeRequests returns every merge request in the repository, oldest
// first.
func (p *Provider) ListMergeRequests(ctx context.Context, repo scm.RepoRef) ([]MergeRequest, error) {
	dir, err := p.mrDir(ctx, repo)
	if err != nil {
		return nil, err
	}
	return readAll(dir)
}

func readAll(dir string) ([]MergeRequest, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("scm local: %w", err)
	}
	var out []MergeRequest
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("scm local: %w", err)
		}
		var mr MergeRequest
		if err := json.Unmarshal(raw, &mr); err != nil {
			return nil, fmt.Errorf("scm local: %s: %w", e.Name(), err)
		}
		out = append(out, mr)
	}
	slices.SortFunc(out, func(a, b MergeRequest) int { return a.Number - b.Number })
	return out, nil
}

func write(dir string, mr MergeRequest) error {
	raw, err := json.MarshalIndent(mr, "", "  ")
	if err != nil {
		return fmt.Errorf("scm local: %w", err)
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%d.tmp", mr.Number))
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("scm local: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, fmt.Sprintf("%d.json", mr.Number))); err != nil {
		return fmt.Errorf("scm local: %w", err)
	}
	return nil
}

func url(repoPath string, n int) string {
	return fmt.Sprintf("file://%s#merge-requests/%d", filepath.ToSlash(repoPath), n)
}

// OpenMergeRequest implements scm.Provider.
func (p *Provider) OpenMergeRequest(ctx context.Context, req scm.MRRequest) (scm.MR, error) {
	if req.IdempotencyKey == "" {
		return scm.MR{}, errors.New("scm local: idempotency key is required")
	}
	src, err := p.GetBranchHead(ctx, req.Repo, req.SourceBranch)
	if err != nil {
		return scm.MR{}, err
	}
	if _, err := p.GetBranchHead(ctx, req.Repo, req.TargetBranch); err != nil {
		return scm.MR{}, err
	}
	repoPath, err := p.RepoPath(req.Repo)
	if err != nil {
		return scm.MR{}, err
	}
	dir, err := p.mrDir(ctx, req.Repo)
	if err != nil {
		return scm.MR{}, err
	}
	var result MergeRequest
	err = withLock(dir, func() error {
		all, err := readAll(dir)
		if err != nil {
			return err
		}
		for _, mr := range all {
			if mr.IdempotencyKey == req.IdempotencyKey {
				result = mr
				return nil
			}
		}
		result = MergeRequest{
			Number: len(all) + 1, IdempotencyKey: req.IdempotencyKey,
			SourceBranch: req.SourceBranch, TargetBranch: req.TargetBranch, SourceSHA: src,
			Title: req.Title, Description: req.Description, CreatedAt: time.Now().UTC(),
		}
		if _, err := git(ctx, repoPath, "update-ref", fmt.Sprintf("refs/merge-requests/%d/head", result.Number), src); err != nil {
			return fmt.Errorf("scm local: %w", err)
		}
		return write(dir, result)
	})
	if err != nil {
		return scm.MR{}, err
	}
	return scm.MR{ID: strconv.Itoa(result.Number), URL: url(repoPath, result.Number), SourceSHA: result.SourceSHA}, nil
}

// CommentMergeRequest implements scm.Provider.
func (p *Provider) CommentMergeRequest(ctx context.Context, ref scm.MRRef, body string) error {
	n, err := strconv.Atoi(ref.ID)
	if err != nil || n <= 0 {
		return fmt.Errorf("%w: merge request %q", scm.ErrNotFound, ref.ID)
	}
	dir, err := p.mrDir(ctx, ref.Repo)
	if err != nil {
		return err
	}
	return withLock(dir, func() error {
		raw, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("%d.json", n)))
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: merge request %d", scm.ErrNotFound, n)
		}
		if err != nil {
			return fmt.Errorf("scm local: %w", err)
		}
		var mr MergeRequest
		if err := json.Unmarshal(raw, &mr); err != nil {
			return fmt.Errorf("scm local: %w", err)
		}
		mr.Comments = append(mr.Comments, Comment{Body: body, CreatedAt: time.Now().UTC()})
		return write(dir, mr)
	})
}

// CommitStatus is a commit status the provider recorded (ADR 0060).
type CommitStatus struct {
	scm.CommitStatus
	UpdatedAt time.Time `json:"updatedAt"`
}

// fullSHA is a whole SHA-1 or SHA-256 object name; it doubles as a file
// name.
var fullSHA = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// SetCommitStatus implements scm.Provider: the status is recorded in the
// repository's git directory, one file per commit, the latest per name.
func (p *Provider) SetCommitStatus(ctx context.Context, repo scm.RepoRef, st scm.CommitStatus) error {
	if err := st.Validate(); err != nil {
		return err
	}
	if !fullSHA.MatchString(st.SHA) {
		return fmt.Errorf("%w: commit %q", scm.ErrNotFound, st.SHA)
	}
	repoPath, err := p.RepoPath(repo)
	if err != nil {
		return err
	}
	if _, err := git(ctx, repoPath, "cat-file", "-e", st.SHA+"^{commit}"); err != nil {
		return fmt.Errorf("%w: commit %s in %s", scm.ErrNotFound, st.SHA, repo.URL)
	}
	dir, err := p.stateDir(ctx, repo, "commit-statuses")
	if err != nil {
		return err
	}
	return withLock(dir, func() error {
		all, err := readStatuses(dir, st.SHA)
		if err != nil {
			return err
		}
		all = slices.DeleteFunc(all, func(c CommitStatus) bool { return c.Name == st.Name })
		all = append(all, CommitStatus{CommitStatus: st, UpdatedAt: time.Now().UTC()})
		raw, err := json.MarshalIndent(all, "", "  ")
		if err != nil {
			return fmt.Errorf("scm local: %w", err)
		}
		tmp := filepath.Join(dir, "."+st.SHA+".tmp")
		if err := os.WriteFile(tmp, raw, 0o644); err != nil {
			return fmt.Errorf("scm local: %w", err)
		}
		if err := os.Rename(tmp, filepath.Join(dir, st.SHA+".json")); err != nil {
			return fmt.Errorf("scm local: %w", err)
		}
		return nil
	})
}

// CommitStatuses returns the statuses recorded on a commit, the latest per
// name, oldest first.
func (p *Provider) CommitStatuses(ctx context.Context, repo scm.RepoRef, sha string) ([]CommitStatus, error) {
	if !fullSHA.MatchString(sha) {
		return nil, fmt.Errorf("%w: commit %q", scm.ErrNotFound, sha)
	}
	dir, err := p.stateDir(ctx, repo, "commit-statuses")
	if err != nil {
		return nil, err
	}
	return readStatuses(dir, sha)
}

func readStatuses(dir, sha string) ([]CommitStatus, error) {
	raw, err := os.ReadFile(filepath.Join(dir, sha+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scm local: %w", err)
	}
	var out []CommitStatus
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("scm local: %s: %w", sha, err)
	}
	return out, nil
}

// CommentIssue implements scm.Provider: local repositories have no issues.
func (p *Provider) CommentIssue(context.Context, scm.RepoRef, string, string) error {
	return scm.ErrNotSupported
}

// VerifyInboundWebhook implements scm.Provider: local repositories send no
// webhooks.
func (p *Provider) VerifyInboundWebhook(*http.Request) (scm.InboundEvent, error) {
	return scm.InboundEvent{}, scm.ErrNotSupported
}
