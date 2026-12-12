// Package vault is the builtin `vault` secret store (ADR 0038): reads any
// HashiCorp Vault (or OpenBao) path, KV v2 and v1 and dynamic engines
// alike, after logging in with a token, Kubernetes auth or AppRole.
package vault

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

// Name is the store's registered name.
const Name = "vault"

// Defaults.
const (
	DefaultTokenEnv          = "VAULT_TOKEN"
	DefaultKubernetesMount   = "kubernetes"
	DefaultAppRoleMount      = "approle"
	DefaultServiceAccountJWT = "/var/run/secrets/kubernetes.io/serviceaccount/token" //nolint:gosec // a path, not a credential
	defaultTimeout           = 10 * time.Second
	maxBody                  = 1 << 20
	// loginMargin is how long before a login token expires it is replaced.
	loginMargin = time.Minute
)

func init() {
	secrets.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (secrets.Store, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the store.
type Config struct {
	// Address is Vault's URL, e.g. https://vault.internal:8200.
	Address string `json:"address"`
	// Namespace is sent as X-Vault-Namespace (Vault Enterprise, HCP).
	Namespace string `json:"namespace,omitempty"`
	// CACert is a PEM file of CAs to trust besides the system's.
	CACert string `json:"caCert,omitempty"`
	Auth   Auth   `json:"auth"`
	// Timeout bounds one request; default 10s.
	Timeout string `json:"timeout,omitempty"`
}

// Auth picks one way to log in. With none set, the token in VAULT_TOKEN is
// used.
type Auth struct {
	Token      *TokenAuth      `json:"token,omitempty"`
	Kubernetes *KubernetesAuth `json:"kubernetes,omitempty"`
	AppRole    *AppRoleAuth    `json:"appRole,omitempty"`
}

// TokenAuth uses a token from an environment variable or a file (read on
// each request, so an agent may rotate it).
type TokenAuth struct {
	Env  string `json:"env,omitempty"`
	File string `json:"file,omitempty"`
}

// KubernetesAuth logs in with the pod's service account token.
type KubernetesAuth struct {
	Role  string `json:"role"`
	Mount string `json:"mount,omitempty"`
	// JWTFile is the service account token (default: the projected one).
	JWTFile string `json:"jwtFile,omitempty"`
}

// AppRoleAuth logs in with a role id and a secret id.
type AppRoleAuth struct {
	RoleID string `json:"roleId"`
	// SecretIDEnv names the variable holding the secret id.
	SecretIDEnv string `json:"secretIdEnv"`
	Mount       string `json:"mount,omitempty"`
}

// Store reads one Vault.
type Store struct {
	base      *url.URL
	namespace string
	http      *http.Client
	auth      authenticator
	now       func() time.Time
}

// authenticator yields the token for the next request; invalidate drops
// a token Vault refused.
type authenticator interface {
	token(ctx context.Context) (string, error)
	invalidate()
}

// New checks c and logs in once.
func New(ctx context.Context, c Config, host plugin.Host) (*Store, error) {
	return newStore(ctx, c, host, time.Now)
}

func newStore(ctx context.Context, c Config, host plugin.Host, now func() time.Time) (*Store, error) {
	base, err := url.Parse(strings.TrimRight(c.Address, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("secrets vault: address %q must be an http(s) URL", c.Address)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("secrets vault: timeout %q is not a positive duration", c.Timeout)
		}
	}
	client := &http.Client{Timeout: timeout}
	if c.CACert != "" {
		pool, err := caPool(c.CACert)
		if err != nil {
			return nil, err
		}
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	}
	s := &Store{base: base, namespace: c.Namespace, http: client, now: now}
	if s.auth, err = s.authenticator(c.Auth, host); err != nil {
		return nil, err
	}
	if _, err := s.auth.token(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func caPool(file string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(file) //nolint:gosec // the operator names the CA file
	if err != nil {
		return nil, fmt.Errorf("secrets vault: caCert: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("secrets vault: caCert %s holds no PEM certificate", file)
	}
	return pool, nil
}

func (s *Store) authenticator(a Auth, host plugin.Host) (authenticator, error) {
	set := 0
	for _, on := range []bool{a.Token != nil, a.Kubernetes != nil, a.AppRole != nil} {
		if on {
			set++
		}
	}
	if set > 1 {
		return nil, errors.New("secrets vault: set one of auth.token, auth.kubernetes and auth.appRole")
	}
	switch {
	case a.Kubernetes != nil:
		k := *a.Kubernetes
		if k.Role == "" {
			return nil, errors.New("secrets vault: auth.kubernetes.role is required")
		}
		jwtFile := orDefault(k.JWTFile, DefaultServiceAccountJWT)
		return &loginAuth{store: s, path: "auth/" + orDefault(k.Mount, DefaultKubernetesMount) + "/login",
			body: func(context.Context) (map[string]string, error) {
				jwt, err := os.ReadFile(jwtFile) //nolint:gosec // the operator names the token file
				if err != nil {
					return nil, fmt.Errorf("secrets vault: service account token: %w", err)
				}
				return map[string]string{"role": k.Role, "jwt": strings.TrimSpace(string(jwt))}, nil
			}}, nil
	case a.AppRole != nil:
		r := *a.AppRole
		if r.RoleID == "" || r.SecretIDEnv == "" {
			return nil, errors.New("secrets vault: auth.appRole needs roleId and secretIdEnv")
		}
		secretID := host.Var(r.SecretIDEnv)
		return &loginAuth{store: s, path: "auth/" + orDefault(r.Mount, DefaultAppRoleMount) + "/login",
			body: func(ctx context.Context) (map[string]string, error) {
				id, err := secretID.Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("secrets vault: AppRole secret id: %w", err)
				}
				return map[string]string{"role_id": r.RoleID, "secret_id": id}, nil
			}}, nil
	}
	t := TokenAuth{Env: DefaultTokenEnv}
	if a.Token != nil {
		t = *a.Token
	}
	if (t.Env == "") == (t.File == "") {
		return nil, errors.New("secrets vault: auth.token needs env or file")
	}
	return staticToken{env: host.Var(t.Env), file: t.File}, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// staticToken reads a token the operator (or an agent) keeps current.
type staticToken struct {
	env  plugin.SecretVar
	file string
}

func (t staticToken) token(ctx context.Context) (string, error) {
	if t.file != "" {
		raw, err := os.ReadFile(t.file)
		if err != nil {
			return "", fmt.Errorf("secrets vault: token file: %w", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	v, err := t.env.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("secrets vault: token: %w", err)
	}
	return v, nil
}

func (staticToken) invalidate() {}

// loginAuth logs in and keeps the token until shortly before it expires.
type loginAuth struct {
	store *Store
	path  string
	body  func(context.Context) (map[string]string, error)

	mu      sync.Mutex
	current string
	expires time.Time // zero: does not expire
}

func (l *loginAuth) token(ctx context.Context) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.store.now()
	if l.current != "" && (l.expires.IsZero() || now.Before(l.expires.Add(-loginMargin))) {
		return l.current, nil
	}
	body, err := l.body(ctx)
	if err != nil {
		return "", err
	}
	var out struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int64  `json:"lease_duration"`
		} `json:"auth"`
	}
	if err := l.store.do(ctx, http.MethodPost, l.path, "", body, &out); err != nil {
		return "", fmt.Errorf("secrets vault: log in at %s: %w", l.path, err)
	}
	if out.Auth.ClientToken == "" {
		return "", fmt.Errorf("secrets vault: log in at %s returned no token", l.path)
	}
	l.current, l.expires = out.Auth.ClientToken, time.Time{}
	if out.Auth.LeaseDuration > 0 {
		l.expires = now.Add(time.Duration(out.Auth.LeaseDuration) * time.Second)
	}
	return l.current, nil
}

func (l *loginAuth) invalidate() {
	l.mu.Lock()
	l.current = ""
	l.mu.Unlock()
}

// Info implements secrets.Store.
func (s *Store) Info() secrets.Info { return secrets.Info{Name: Name} }

// readResponse is a logical read: the KV v1 and dynamic shape, with KV v2
// nesting its fields under data.data and data.metadata.
type readResponse struct {
	Data          map[string]any `json:"data"`
	LeaseID       string         `json:"lease_id"`
	LeaseDuration int64          `json:"lease_duration"`
}

// Get implements secrets.Store. path is a full logical path such as
// secret/data/bloomery/github (KV v2), kv/bloomery (KV v1) or
// database/creds/app (dynamic; its lease becomes ExpiresAt).
func (s *Store) Get(ctx context.Context, path, key string) (secrets.Secret, error) {
	path = strings.Trim(path, "/")
	if path == "" || strings.Contains(path, "..") || strings.ContainsAny(path, "?#") {
		return secrets.Secret{}, fmt.Errorf("secrets vault: path %q is not a logical path", path)
	}
	var out readResponse
	err := s.authed(ctx, http.MethodGet, path, &out)
	if err != nil {
		return secrets.Secret{}, err
	}
	fields, version := out.Data, ""
	if inner, ok := out.Data["data"].(map[string]any); ok {
		if meta, ok := out.Data["metadata"].(map[string]any); ok { // KV v2
			fields = inner
			if v, ok := meta["version"].(float64); ok {
				version = strconv.FormatInt(int64(v), 10)
			}
		}
	}
	value, err := pick(path, key, fields)
	if err != nil {
		return secrets.Secret{}, err
	}
	sec := secrets.Secret{Value: value, Version: version}
	if out.LeaseID != "" && out.LeaseDuration > 0 { // KV v1's ttl is advisory and has no lease id
		sec.ExpiresAt = s.now().Add(time.Duration(out.LeaseDuration) * time.Second)
	}
	return sec, nil
}

func pick(path, key string, fields map[string]any) (string, error) {
	if key == "" {
		if len(fields) != 1 {
			return "", fmt.Errorf("secrets vault: %s holds %d fields: name one with key", path, len(fields))
		}
		for k := range fields {
			key = k
		}
	}
	v, ok := fields[key]
	if !ok {
		return "", fmt.Errorf("secrets vault: %s has no field %q: %w", path, key, secrets.ErrNotFound)
	}
	str, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("secrets vault: %s: field %q is not a string", path, key)
	}
	return str, nil
}

// authed sends a request with the current token; a token Vault refuses
// is dropped and the request is sent once more with a new one.
func (s *Store) authed(ctx context.Context, method, path string, out any) error {
	for attempt := 0; ; attempt++ {
		token, err := s.auth.token(ctx)
		if err != nil {
			return err
		}
		err = s.do(ctx, method, path, token, nil, out)
		var ve *vaultError
		if attempt == 0 && errors.As(err, &ve) && ve.status == http.StatusForbidden {
			s.auth.invalidate()
			continue
		}
		return err
	}
}

// vaultError is a non-2xx answer.
type vaultError struct {
	status int
	errors []string
}

func (e *vaultError) Error() string {
	msg := fmt.Sprintf("HTTP %d", e.status)
	if kind := e.Unwrap(); kind != nil {
		msg += " (" + kind.Error() + ")"
	}
	if len(e.errors) > 0 {
		msg += ": " + strings.Join(e.errors, "; ")
	}
	return msg
}

func (e *vaultError) Unwrap() error {
	switch e.status {
	case http.StatusNotFound: // Vault also answers 404 for paths it hides
		return secrets.ErrNotFound
	case http.StatusForbidden:
		return secrets.ErrForbidden
	}
	return nil
}

func (s *Store) do(ctx context.Context, method, path, token string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("secrets vault: encode request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	u := s.base.JoinPath("v1", path)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return fmt.Errorf("secrets vault: %w", err)
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if s.namespace != "" {
		req.Header.Set("X-Vault-Namespace", s.namespace)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("secrets vault: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("secrets vault: read %s: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("secrets vault: %s %s: %w", method, path, &vaultError{status: resp.StatusCode, errors: e.Errors})
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("secrets vault: decode %s: %w", path, err)
	}
	return nil
}
