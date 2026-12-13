// Package skillstest serves skill sources for tests without a network
// (ADR 0076): git repositories over smart HTTP (git http-backend) and skill
// artifacts in an in-memory OCI registry, both optionally behind basic auth.
package skillstest

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// Auth is a basic-auth pair a test server requires; zero: none.
type Auth struct{ User, Password string }

func (a Auth) wrap(h http.Handler) http.Handler {
	if a.Password == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != a.User || p != a.Password {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// Git runs git in dir and returns its trimmed output.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Repo is a bare repository served over HTTP, with a work tree to commit
// from.
type Repo struct {
	t    testing.TB
	work string
	// URL is the repository's http:// URL on 127.0.0.1.
	URL string
}

// GitServer creates an empty repository served at <url>/skills.git.
func GitServer(t testing.TB, auth Auth) *Repo {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "skills.git")
	Git(t, root, "init", "-q", "--bare", "-b", "main", bare)
	Git(t, bare, "config", "http.receivepack", "false")
	work := filepath.Join(root, "work")
	Git(t, root, "init", "-q", "-b", "main", work)
	execPath := Git(t, root, "--exec-path")
	h := &cgi.Handler{Path: filepath.Join(execPath, "git-http-backend"),
		Env:    []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1"},
		Logger: log.New(io.Discard, "", 0)}
	srv := httptest.NewServer(auth.wrap(h))
	t.Cleanup(srv.Close)
	return &Repo{t: t, work: work, URL: srv.URL + "/skills.git"}
}

// Commit writes files (path → content; a path ending in "@x" is written
// executable without the suffix) to the work tree, commits, pushes to the
// bare repository's main and returns the commit id.
func (r *Repo) Commit(files map[string]string) string {
	r.t.Helper()
	for p, body := range files {
		mode := os.FileMode(0o644)
		if s, ok := strings.CutSuffix(p, "@x"); ok {
			p, mode = s, 0o755
		}
		full := filepath.Join(r.work, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), mode); err != nil { //nolint:gosec // test fixture
			r.t.Fatal(err)
		}
	}
	Git(r.t, r.work, "add", "-A")
	Git(r.t, r.work, "commit", "-q", "-m", "c", "--allow-empty")
	Git(r.t, r.work, "push", "-q", "-f", filepath.Join(filepath.Dir(r.work), "skills.git"), "HEAD:main")
	return Git(r.t, r.work, "rev-parse", "HEAD")
}

// Symlink adds a symbolic link to the work tree (committed by the next
// Commit).
func (r *Repo) Symlink(target, link string) {
	r.t.Helper()
	full := filepath.Join(r.work, filepath.FromSlash(link))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		r.t.Fatal(err)
	}
}

// Registry starts an in-memory OCI registry and returns its host:port.
func Registry(t testing.TB, auth Auth) string {
	t.Helper()
	srv := httptest.NewServer(auth.wrap(registry.New(registry.Logger(log.New(io.Discard, "", 0)))))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// TarOf builds a tar of files (path → content), directories first, the
// way `tar` of a skill directory would.
func TarOf(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755})
	for p, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "./" + p, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// PushArtifact pushes an artifact whose layers have the given media type
// to ref (host/repo:tag, plain HTTP) and returns its manifest digest.
// Credentials, if set, are sent as basic auth.
func PushArtifact(ctx context.Context, t testing.TB, ref string, auth Auth, mediaType types.MediaType, layers ...[]byte) string {
	t.Helper()
	r, err := name.ParseReference(ref)
	if err != nil {
		t.Fatal(err)
	}
	img := mutate.MediaType(empty.Image, types.OCIManifestSchema1)
	for _, l := range layers {
		img, err = mutate.AppendLayers(img, static.NewLayer(l, mediaType))
		if err != nil {
			t.Fatal(err)
		}
	}
	opts := []remote.Option{remote.WithContext(ctx)}
	if auth.Password != "" {
		opts = append(opts, remote.WithAuth(basic(auth)))
	}
	if err := remote.Write(r, img, opts...); err != nil {
		t.Fatal(err)
	}
	d, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return d.String()
}
