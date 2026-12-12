// Package vaulttest is an in-memory Vault for tests: KV v2 and v1 mounts,
// a dynamic path with leases, token, Kubernetes and AppRole logins, and a
// namespace check.
package vaulttest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Server is a fake Vault. Paths under "secret/" are KV v2, under "kv/"
// KV v1, and "database/creds/<role>" returns new credentials with a lease.
type Server struct {
	*httptest.Server
	// Namespace, when set, is required in X-Vault-Namespace.
	Namespace string
	// RootToken is always accepted.
	RootToken string
	// KubernetesRole and KubernetesJWT are the accepted Kubernetes login;
	// RoleID and SecretID the accepted AppRole login.
	KubernetesRole, KubernetesJWT string
	RoleID, SecretID              string
	// LoginTTL is the lease of tokens from logins.
	LoginTTL time.Duration

	mu     sync.Mutex
	kv2    map[string]kv2Secret
	kv1    map[string]map[string]any
	tokens map[string]bool
	logins int
	issued int
}

type kv2Secret struct {
	data    map[string]any
	version int
}

// New starts a fake Vault that accepts rootToken.
func New(rootToken string) *Server {
	s := &Server{RootToken: rootToken, LoginTTL: time.Hour, kv2: map[string]kv2Secret{}, kv1: map[string]map[string]any{},
		tokens: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// PutKV2 writes a new version of secret/data/<path>.
func (s *Server) PutKV2(path string, data map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.kv2[path]
	s.kv2[path] = kv2Secret{data: data, version: prev.version + 1}
}

// PutKV1 writes kv/<path>.
func (s *Server) PutKV1(path string, data map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kv1[path] = data
}

// RevokeLogins makes every token from a login invalid.
func (s *Server) RevokeLogins() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = map[string]bool{}
}

// Logins counts successful logins.
func (s *Server) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if s.Namespace != "" && r.Header.Get("X-Vault-Namespace") != s.Namespace {
		fail(w, http.StatusForbidden, "namespace not authorized")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	if strings.HasSuffix(path, "/login") && r.Method == http.MethodPost {
		s.login(w, r, path)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tok := r.Header.Get("X-Vault-Token")
	if tok == "" || (tok != s.RootToken && !s.tokens[tok]) {
		fail(w, http.StatusForbidden, "permission denied")
		return
	}
	switch {
	case strings.HasPrefix(path, "secret/data/"):
		sec, ok := s.kv2[strings.TrimPrefix(path, "secret/data/")]
		if !ok {
			fail(w, http.StatusNotFound)
			return
		}
		reply(w, map[string]any{"lease_id": "", "lease_duration": 0, "data": map[string]any{
			"data": sec.data, "metadata": map[string]any{"version": sec.version, "destroyed": false}}})
	case strings.HasPrefix(path, "kv/"):
		data, ok := s.kv1[strings.TrimPrefix(path, "kv/")]
		if !ok {
			fail(w, http.StatusNotFound)
			return
		}
		reply(w, map[string]any{"lease_id": "", "lease_duration": 2764800, "data": data})
	case strings.HasPrefix(path, "database/creds/"):
		s.issued++
		reply(w, map[string]any{"lease_id": path + "/" + randomID(), "lease_duration": 3600, "renewable": true,
			"data": map[string]any{"username": "v-app-" + randomID()[:6], "password": randomID()}})
	default:
		fail(w, http.StatusNotFound)
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request, path string) {
	var in map[string]string
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "bad body")
		return
	}
	ok := false
	switch path {
	case "auth/kubernetes/login":
		ok = s.KubernetesRole != "" && in["role"] == s.KubernetesRole && in["jwt"] == s.KubernetesJWT
	case "auth/approle/login":
		ok = s.RoleID != "" && in["role_id"] == s.RoleID && in["secret_id"] == s.SecretID
	}
	if !ok {
		fail(w, http.StatusBadRequest, "invalid credentials")
		return
	}
	tok := "hvs." + randomID()
	s.mu.Lock()
	s.tokens[tok] = true
	s.logins++
	s.mu.Unlock()
	reply(w, map[string]any{"auth": map[string]any{"client_token": tok, "lease_duration": int(s.LoginTTL.Seconds()), "renewable": true}})
}

func randomID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, errs ...string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if errs == nil {
		errs = []string{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": errs})
}
