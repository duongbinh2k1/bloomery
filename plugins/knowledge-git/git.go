// Package git is the builtin `git` knowledge connector: Markdown kept in a
// repository, such as docs-as-code, ADRs and runbooks (ADR 0026).
//
// Server config: {allowedURLs: ["https://git.example.com/docs/"],
// tokenEnv, username, cacheDir, timeout}. Source config: {url, ref,
// paths, webURL}. The url must start with an allowed prefix, so a source
// cannot point the server at another host or borrow its token there.
//
// The connector needs the git binary. It keeps a bare repository per URL
// in cacheDir, fetches the ref shallowly, and reads matching blobs without
// checking anything out; the token goes to git as an HTTP header through
// the environment, never on disk or in a URL.
package git

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/duongbinh2k1/bloomery/pkg/glob"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
)

// Name is the connector's registered name.
const Name = "git"

// Defaults.
const (
	DefaultUsername = "bloomery"
	DefaultTimeout  = 2 * time.Minute
	DefaultRef      = "HEAD"
)

// DefaultPaths are read when a source names none.
var DefaultPaths = []string{"**/*.md"}

// refPattern keeps refs to what git accepts and away from options.
var refPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]{0,199}$`)

// Config is the server-side configuration.
type Config struct {
	// AllowedURLs are the prefixes source URLs must start with; each ends
	// with "/" (https://git.example.com/docs/). file:// prefixes are for
	// tests and local mirrors.
	AllowedURLs []string `json:"allowedURLs"`
	// TokenEnv names the secret sent as the HTTP Basic password; unset
	// fetches anonymously.
	TokenEnv string `json:"tokenEnv,omitempty"`
	// Username goes with the token (bloomery; GitHub and GitLab accept any).
	Username string `json:"username,omitempty"`
	// CacheDir holds one bare repository per URL (default: the user cache
	// directory).
	CacheDir string `json:"cacheDir,omitempty"`
	// Timeout bounds one sync (2m).
	Timeout string `json:"timeout,omitempty"`
}

// Source is a KnowledgeSource's spec.config.
type Source struct {
	URL   string   `json:"url"`
	Ref   string   `json:"ref,omitempty"`
	Paths []string `json:"paths,omitempty"`
	// WebURL, when set, prefixes document paths to link to them, e.g.
	// https://github.com/acme/handbook/blob/main.
	WebURL string `json:"webURL,omitempty"`
}

func init() {
	knowledge.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (knowledge.Connector, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Connector fetches from allowed repositories.
type Connector struct {
	cfg       Config
	token     plugin.SecretVar // zero when TokenEnv is unset
	protocols string
	timeout   time.Duration
	mu        sync.Mutex // one git operation at a time on the cache
}

// New checks the config and that the token, if named, is set.
func New(ctx context.Context, c Config, host plugin.Host) (*Connector, error) {
	if len(c.AllowedURLs) == 0 {
		return nil, errors.New("git: allowedURLs is required")
	}
	var schemes []string
	for _, p := range c.AllowedURLs {
		u, err := url.Parse(p)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "file") || !strings.HasSuffix(p, "/") ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("git: allowedURLs entry %q must be an http(s) or file URL ending with / and without credentials", p)
		}
		if !slices.Contains(schemes, u.Scheme) {
			schemes = append(schemes, u.Scheme)
		}
	}
	if c.Username == "" {
		c.Username = DefaultUsername
	}
	if c.CacheDir == "" {
		dir, err := os.UserCacheDir()
		if err != nil {
			return nil, fmt.Errorf("git: cacheDir: %w", err)
		}
		c.CacheDir = filepath.Join(dir, "bloomery", "knowledge-git")
	}
	timeout := DefaultTimeout
	if c.Timeout != "" {
		d, err := time.ParseDuration(c.Timeout)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("git: timeout %q is not a positive duration", c.Timeout)
		}
		timeout = d
	}
	k := &Connector{cfg: c, protocols: strings.Join(schemes, ":"), timeout: timeout}
	if c.TokenEnv != "" {
		k.token = host.Var(c.TokenEnv)
		if err := k.token.Check(ctx); err != nil {
			return nil, fmt.Errorf("git: tokenEnv: %w", err)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git: the git binary is not on PATH")
	}
	return k, nil
}

// Info names the connector.
func (k *Connector) Info() knowledge.Info { return knowledge.Info{Name: Name} }

// Validate checks the source against the allowed URLs.
func (k *Connector) Validate(cfg plugin.Config) error {
	_, err := k.source(cfg)
	return err
}

func (k *Connector) source(cfg plugin.Config) (Source, error) {
	var s Source
	if err := cfg.Decode(&s); err != nil {
		return s, fmt.Errorf("%w: %w", knowledge.ErrInvalidSource, err)
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(s.URL, "..") ||
		!slices.ContainsFunc(k.cfg.AllowedURLs, func(p string) bool { return strings.HasPrefix(s.URL, p) && len(s.URL) > len(p) }) {
		return s, fmt.Errorf("%w: url %q is not below an allowed URL of this connector", knowledge.ErrInvalidSource, s.URL)
	}
	if s.Ref == "" {
		s.Ref = DefaultRef
	}
	if !refPattern.MatchString(s.Ref) || strings.Contains(s.Ref, "..") {
		return s, fmt.Errorf("%w: invalid ref %q", knowledge.ErrInvalidSource, s.Ref)
	}
	if len(s.Paths) == 0 {
		s.Paths = DefaultPaths
	}
	for _, p := range s.Paths {
		if !glob.Valid(p) {
			return s, fmt.Errorf("%w: invalid path pattern %q", knowledge.ErrInvalidSource, p)
		}
	}
	if s.WebURL != "" {
		w, err := url.Parse(s.WebURL)
		if err != nil || (w.Scheme != "https" && w.Scheme != "http") || w.Host == "" {
			return s, fmt.Errorf("%w: webURL %q must be an http(s) URL", knowledge.ErrInvalidSource, s.WebURL)
		}
	}
	return s, nil
}

// Sync fetches the ref; when its commit is the cursor nothing changed,
// otherwise every matching document of the commit is returned.
func (k *Connector) Sync(ctx context.Context, cfg plugin.Config, cursor string) (knowledge.Changes, error) {
	s, err := k.source(cfg)
	if err != nil {
		return knowledge.Changes{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, k.timeout)
	defer cancel()
	k.mu.Lock()
	defer k.mu.Unlock()
	env, err := k.env(ctx)
	if err != nil {
		return knowledge.Changes{}, err
	}
	sum := sha256.Sum256([]byte(s.URL))
	dir := filepath.Join(k.cfg.CacheDir, hex.EncodeToString(sum[:16])+".git")
	r := repo{dir: dir, env: env}
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return knowledge.Changes{}, fmt.Errorf("git: cache: %w", err)
		}
		if _, err := r.run(ctx, nil, "init", "--quiet", "--bare"); err != nil {
			return knowledge.Changes{}, err
		}
	}
	if _, err := r.run(ctx, nil, "fetch", "--quiet", "--depth=1", "--no-tags", "--", s.URL, "+"+s.Ref+":refs/bloomery/head"); err != nil {
		return knowledge.Changes{}, err
	}
	out, err := r.run(ctx, nil, "rev-parse", "--verify", "refs/bloomery/head^{commit}")
	if err != nil {
		return knowledge.Changes{}, err
	}
	commit := strings.TrimSpace(string(out))
	if commit == cursor {
		return knowledge.Changes{Cursor: cursor}, nil
	}
	docs, err := k.read(ctx, r, s, commit)
	if err != nil {
		return knowledge.Changes{}, err
	}
	return knowledge.Changes{Documents: docs, Complete: true, Cursor: commit}, nil
}

// read returns the matching blobs of commit.
func (k *Connector) read(ctx context.Context, r repo, s Source, commit string) ([]knowledge.Document, error) {
	out, err := r.run(ctx, nil, "ls-tree", "-r", "-z", "--long", commit)
	if err != nil {
		return nil, err
	}
	type blob struct{ sha, path string }
	var blobs []blob
	for entry := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		meta, p, ok := strings.Cut(entry, "\t") // <mode> SP <type> SP <sha> SP+ <size> TAB <path>
		f := strings.Fields(meta)
		if !ok || len(f) != 4 || f[1] != "blob" || f[0] == "120000" {
			continue // trees, submodules, symbolic links
		}
		size, err := strconv.Atoi(f[3])
		if err != nil || size > knowledge.MaxDocumentBytes ||
			!slices.ContainsFunc(s.Paths, func(g string) bool { return glob.Match(g, p) }) {
			continue
		}
		if len(blobs) == knowledge.MaxDocuments {
			return nil, fmt.Errorf("git: %s has more than %d matching documents", s.URL, knowledge.MaxDocuments)
		}
		blobs = append(blobs, blob{sha: f[2], path: p})
	}
	var in bytes.Buffer
	for _, b := range blobs {
		in.WriteString(b.sha + "\n")
	}
	out, err = r.run(ctx, &in, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(bytes.NewReader(out))
	docs := make([]knowledge.Document, 0, len(blobs))
	for _, b := range blobs {
		header, err := br.ReadString('\n') // <sha> SP blob SP <size>
		if err != nil {
			return nil, fmt.Errorf("git: read %s: %w", b.path, err)
		}
		f := strings.Fields(header)
		if len(f) != 3 || f[0] != b.sha {
			return nil, fmt.Errorf("git: unexpected cat-file output for %s", b.path)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, fmt.Errorf("git: unexpected cat-file size for %s", b.path)
		}
		data := make([]byte, size+1) // content and its trailing newline
		if _, err := io.ReadFull(br, data); err != nil {
			return nil, fmt.Errorf("git: read %s: %w", b.path, err)
		}
		text := string(data[:size])
		if !utf8.ValidString(text) {
			continue
		}
		d := knowledge.Document{ID: b.path, Version: b.sha, Title: knowledge.Title(b.path, text), Text: text}
		if s.WebURL != "" {
			d.URI = strings.TrimSuffix(s.WebURL, "/") + "/" + b.path
		}
		docs = append(docs, d)
	}
	return docs, nil
}

// env is a minimal environment: no prompts, no user or system config,
// only the allowed protocols, and the token as an HTTP header.
func (k *Connector) env(ctx context.Context) ([]string, error) {
	// Redirects are not followed: the header would go to wherever the
	// allowed host points.
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + k.cfg.CacheDir, "GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL=" + k.protocols, "LC_ALL=C",
		"GIT_CONFIG_KEY_0=http.followRedirects", "GIT_CONFIG_VALUE_0=false"}
	if k.cfg.TokenEnv == "" {
		return append(env, "GIT_CONFIG_COUNT=1"), nil
	}
	token, err := k.token.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("git: tokenEnv: %w", err)
	}
	auth := base64.StdEncoding.EncodeToString([]byte(k.cfg.Username + ":" + token))
	return append(env, "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_1=http.extraHeader",
		"GIT_CONFIG_VALUE_1=Authorization: Basic "+auth), nil
}

// repo runs git in a bare repository.
type repo struct {
	dir string
	env []string
}

func (r repo) run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + r.dir}, args...)...)
	cmd.Env = r.env
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[:500]
		}
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
	}
	return out, nil
}
