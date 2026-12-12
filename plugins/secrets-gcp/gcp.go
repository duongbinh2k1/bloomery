// Package gcp is the builtin `gcp-secretmanager` secret store (ADR 0063):
// reads Google Cloud Secret Manager versions with AccessSecretVersion,
// authenticated with Application Default Credentials (a credentials file
// such as Workload Identity Federation's, or the metadata server, which
// serves Workload Identity Federation for GKE and attached service
// accounts).
package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

// Name is the store's registered name.
const Name = "gcp-secretmanager"

const (
	// DefaultEndpoint is Secret Manager's global endpoint.
	DefaultEndpoint = "https://secretmanager.googleapis.com"
	scope           = "https://www.googleapis.com/auth/cloud-platform"
	defaultTimeout  = 10 * time.Second
	maxBody         = 1 << 20
)

func init() {
	secrets.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, _ plugin.Host) (secrets.Store, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c)
	})
}

// Config configures the store.
type Config struct {
	// Project completes short paths; default the credentials' project.
	Project string `json:"project,omitempty"`
	// Endpoint overrides DefaultEndpoint (a regional or private endpoint).
	Endpoint string `json:"endpoint,omitempty"`
	// Timeout bounds one request; default 10s.
	Timeout string `json:"timeout,omitempty"`
}

// Store reads Secret Manager.
type Store struct {
	endpoint *url.URL
	project  string
	http     *http.Client
	tokens   oauth2.TokenSource
}

// New checks c, finds the Application Default Credentials and fetches a
// token once.
func New(ctx context.Context, c Config) (*Store, error) {
	endpoint, err := url.Parse(strings.TrimRight(orDefault(c.Endpoint, DefaultEndpoint), "/"))
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" {
		return nil, fmt.Errorf("secrets gcp: endpoint %q must be an http(s) URL", c.Endpoint)
	}
	if c.Project != "" && !segment.MatchString(c.Project) {
		return nil, fmt.Errorf("secrets gcp: project %q is not a project id", c.Project)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("secrets gcp: timeout %q is not a positive duration", c.Timeout)
		}
	}
	client := &http.Client{Timeout: timeout}
	// Token sources keep the context they are built with for every later
	// refresh: it must outlive start-up.
	tokenCtx := context.WithValue(context.WithoutCancel(ctx), oauth2.HTTPClient, client)
	creds, err := google.FindDefaultCredentials(tokenCtx, scope)
	if err != nil {
		return nil, fmt.Errorf("secrets gcp: credentials: %w", err)
	}
	s := &Store{endpoint: endpoint, project: orDefault(c.Project, creds.ProjectID), http: client, tokens: creds.TokenSource}
	if _, err := s.tokens.Token(); err != nil {
		return nil, fmt.Errorf("secrets gcp: credentials: %w", err)
	}
	return s, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// segment is one part of a resource name: project ids and numbers,
// locations, secret ids, version numbers and aliases.
var segment = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Info implements secrets.Store.
func (s *Store) Info() secrets.Info { return secrets.Info{Name: Name} }

// Get implements secrets.Store. path is a secret's resource name
// (projects/<p>/secrets/<s>, with locations/<l>/ for a regional secret)
// or, with the store's project, <s>; either may end in /versions/<v>, a
// version number, an alias or latest (the default). key picks a field of
// a payload holding a JSON object; "" returns the payload whole. Version
// is the version number that was read.
func (s *Store) Get(ctx context.Context, path, key string) (secrets.Secret, error) {
	name, err := s.resource(path)
	if err != nil {
		return secrets.Secret{}, err
	}
	var out struct {
		Name    string `json:"name"`
		Payload struct {
			Data       []byte `json:"data"`
			DataCrc32c string `json:"dataCrc32c"`
		} `json:"payload"`
	}
	if err := s.access(ctx, name, &out); err != nil {
		return secrets.Secret{}, fmt.Errorf("secrets gcp: %s: %w", name, err)
	}
	raw := out.Payload.Data
	if out.Payload.DataCrc32c != "" {
		want, err := strconv.ParseInt(out.Payload.DataCrc32c, 10, 64)
		if err != nil || uint32(want) != crc32.Checksum(raw, crc32.MakeTable(crc32.Castagnoli)) { //nolint:gosec // a CRC32C is 32 bits
			return secrets.Secret{}, fmt.Errorf("secrets gcp: %s: payload does not match its CRC32C", name)
		}
	}
	value := string(raw)
	if key != "" {
		if value, err = secrets.JSONField(raw, key); err != nil {
			return secrets.Secret{}, fmt.Errorf("secrets gcp: %s: %w", name, err)
		}
	}
	return secrets.Secret{Value: value, Version: out.Name[strings.LastIndexByte(out.Name, '/')+1:]}, nil
}

// resource turns path into a version's full resource name.
func (s *Store) resource(path string) (string, error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if parts[0] != "projects" {
		if s.project == "" {
			return "", fmt.Errorf("secrets gcp: path %q needs projects/<p>/ or the store's project", path)
		}
		parts = append([]string{"projects", s.project, "secrets"}, parts...)
	}
	if n := len(parts); n < 2 || parts[n-2] != "versions" {
		parts = append(parts, "versions", "latest")
	}
	n := len(parts)
	shape := n == 6 || (n == 8 && parts[2] == "locations")
	if !shape || parts[n-4] != "secrets" {
		return "", fmt.Errorf("secrets gcp: path %q is not projects/<p>/[locations/<l>/]secrets/<s>[/versions/<v>]", path)
	}
	for _, p := range parts {
		if !segment.MatchString(p) {
			return "", fmt.Errorf("secrets gcp: path %q: %q is not a resource id", path, p)
		}
	}
	return strings.Join(parts, "/"), nil
}

func (s *Store) access(ctx context.Context, name string, out any) error {
	token, err := s.tokens.Token()
	if err != nil {
		return fmt.Errorf("credentials: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint.String()+"/v1/"+name+":access", nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	token.SetAuthHeader(req)
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("AccessSecretVersion: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct {
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return &apiError{status: resp.StatusCode, code: e.Error.Status, message: e.Error.Message}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("decode response: not AccessSecretVersion's JSON") // the body holds the secret: not quoted
	}
	return nil
}

// apiError is a non-2xx answer in Google's error model.
type apiError struct {
	status        int
	code, message string
}

func (e *apiError) Error() string {
	msg := fmt.Sprintf("HTTP %d", e.status)
	if e.code != "" {
		msg += " " + e.code
	}
	if e.message != "" {
		msg += ": " + e.message
	}
	return msg
}

func (e *apiError) Unwrap() error {
	switch e.status {
	case http.StatusNotFound: // a secret, or a version of it, that does not exist
		return secrets.ErrNotFound
	case http.StatusForbidden, http.StatusUnauthorized:
		return secrets.ErrForbidden
	}
	return nil
}
