package skills

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	bundlepkg "github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// SourcesConfig is server.yaml skills.sources (ADR 0076). Fetching is off
// while AllowedHosts is empty.
type SourcesConfig struct {
	// AllowedHosts are the hosts (with a port when the source names one)
	// the server may fetch skill sources from.
	AllowedHosts []string `yaml:"allowedHosts"`
	// Credentials are bound to a host by the operator; a Skill cannot pick
	// one. Values are secret names (ADR 0038).
	Credentials map[string]Credential `yaml:"credentials"`
}

// Credential names the secrets holding a username and a password or
// token for one host.
type Credential struct {
	UsernameEnv string `yaml:"usernameEnv"`
	PasswordEnv string `yaml:"passwordEnv"`
}

// Enabled reports whether any host is allowed.
func (c SourcesConfig) Enabled() bool { return len(c.AllowedHosts) > 0 }

// Validate checks the configuration's shape.
func (c SourcesConfig) Validate() error {
	for _, h := range c.AllowedHosts {
		if h == "" || h != strings.ToLower(h) || strings.ContainsAny(h, "/@ ") {
			return fmt.Errorf("skills.sources.allowedHosts: %q must be a lowercase host[:port]", h)
		}
	}
	for h, cr := range c.Credentials {
		if !slices.Contains(c.AllowedHosts, h) {
			return fmt.Errorf("skills.sources.credentials: %q is not in allowedHosts", h)
		}
		if cr.PasswordEnv == "" {
			return fmt.Errorf("skills.sources.credentials.%s: passwordEnv is required", h)
		}
	}
	return nil
}

// fetchTimeout bounds one fetch, git or OCI.
const fetchTimeout = 2 * time.Minute

// Fetcher fetches skill bundles from git and OCI sources for the server
// (ADR 0076). What it returns is untrusted: callers store it through
// Store.Put, which checks and scans it like a pushed bundle.
type Fetcher struct {
	cfg     SourcesConfig
	secrets plugin.Secrets
	// gitBin is the git executable; tests may point it elsewhere.
	gitBin string
}

// NewFetcher returns a fetcher over cfg; secrets resolves credential names.
func NewFetcher(cfg SourcesConfig, secrets plugin.Secrets) (*Fetcher, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if secrets == nil {
		secrets = plugin.EnvSecrets{}
	}
	return &Fetcher{cfg: cfg, secrets: secrets, gitBin: "git"}, nil
}

// Fetched is a bundle built from a source, and what the source resolved
// to: the commit for git, the manifest digest for OCI.
type Fetched struct {
	Bundle   skill.Bundle
	Resolved string
}

// Fetch reads src and builds the canonical bundle. It refuses hosts not in
// the allowlist before connecting.
func (f *Fetcher) Fetch(ctx context.Context, src api.SkillSource) (Fetched, error) {
	if err := src.Check(); err != nil {
		return Fetched{}, err
	}
	host := src.Host()
	if !slices.Contains(f.cfg.AllowedHosts, host) {
		return Fetched{}, fmt.Errorf("skill source host %q is not in this server's skills.sources.allowedHosts", host)
	}
	user, pass, err := f.credential(ctx, host)
	if err != nil {
		return Fetched{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	var files []skill.File
	var resolved string
	if src.Git != nil {
		files, err = f.fetchGit(ctx, *src.Git, user, pass)
		resolved = src.Git.Commit
	} else {
		files, resolved, err = fetchOCI(ctx, src.OCI, user, pass)
	}
	if err != nil {
		return Fetched{}, fmt.Errorf("fetch %s: %w", src.String(), err)
	}
	b, err := skill.New(files)
	if err != nil {
		return Fetched{}, fmt.Errorf("fetch %s: %w", src.String(), err)
	}
	return Fetched{Bundle: b, Resolved: resolved}, nil
}

// credential resolves the secrets configured for host; empty without one.
func (f *Fetcher) credential(ctx context.Context, host string) (string, string, error) {
	cr, ok := f.cfg.Credentials[host]
	if !ok {
		return "", "", nil
	}
	var user string
	if cr.UsernameEnv != "" {
		u, err := f.secrets.Secret(ctx, cr.UsernameEnv)
		if err != nil {
			return "", "", fmt.Errorf("credentials for %s: secret %s: %w", host, cr.UsernameEnv, err)
		}
		user = u
	}
	pass, err := f.secrets.Secret(ctx, cr.PasswordEnv)
	if err != nil {
		return "", "", fmt.Errorf("credentials for %s: secret %s: %w", host, cr.PasswordEnv, err)
	}
	return user, pass, nil
}

// readTar reads the regular files of a tar under dir (empty: all), with
// paths made relative to dir. Directory entries are skipped; links and
// other entries are refused, as for a pushed bundle.
func readTar(r io.Reader, dir string) ([]skill.File, error) {
	tr := tar.NewReader(r)
	var files []skill.File
	total := 0
	prefix := ""
	if dir != "" {
		prefix = strings.TrimSuffix(dir, "/") + "/"
	}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader || name == "" {
			continue
		}
		if prefix != "" {
			rest, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}
			name = rest
		}
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%s is not a regular file (links are not allowed in a skill)", path.Join(dir, name))
		}
		if len(files) >= bundlepkg.MaxFiles {
			return nil, fmt.Errorf("more than %d files", bundlepkg.MaxFiles)
		}
		body, err := io.ReadAll(io.LimitReader(tr, int64(bundlepkg.MaxBytes-total)+1))
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		if total += len(body); total > bundlepkg.MaxBytes {
			return nil, fmt.Errorf("larger than %d bytes", bundlepkg.MaxBytes)
		}
		files = append(files, skill.File{Path: name, Mode: fs.FileMode(h.Mode).Perm(), Data: body})
	}
}

// maybeGunzip returns data expanded when gz is true, at most limit bytes.
func maybeGunzip(data []byte, gz bool, limit int) ([]byte, error) {
	if !gz {
		return data, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("gzip: %w", err)
	}
	out, err := io.ReadAll(io.LimitReader(zr, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("gzip: %w", err)
	}
	if len(out) > limit {
		return nil, fmt.Errorf("layer expands to more than %d bytes", limit)
	}
	return out, nil
}
