// Package gcptest is an in-memory Google Cloud Secret Manager for tests:
// AccessSecretVersion with version numbers, aliases and latest, an OAuth
// token endpoint for a credentials file, and the metadata server's token
// and project endpoints (GCE_METADATA_HOST).
package gcptest

import (
	"encoding/json"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// RefreshToken is the refresh token the token endpoint accepts.
const RefreshToken = "refresh-1"

// Server is a fake Secret Manager.
type Server struct {
	*httptest.Server
	// Project is what the metadata server reports.
	Project string
	// TokenTTL is the expires_in of issued tokens, in seconds.
	TokenTTL int
	// CorruptChecksum makes payloads disagree with their dataCrc32c.
	CorruptChecksum bool
	// DenyTokens makes the token endpoints refuse.
	DenyTokens bool

	mu      sync.Mutex
	secrets map[string]*secret // projects/<p>/[locations/<l>/]secrets/<s>
	tokens  map[string]bool
	issued  int
}

type secret struct {
	versions []string // versions[n-1] is version n
	aliases  map[string]int
}

// New starts a fake whose metadata server reports project.
func New(project string) *Server {
	s := &Server{Project: project, TokenTTL: 3600, secrets: map[string]*secret{}, tokens: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", s.serveRefresh)
	mux.HandleFunc("GET /computeMetadata/v1/instance/service-accounts/default/token", s.serveMetadataToken)
	mux.HandleFunc("GET /computeMetadata/v1/project/project-id", s.serveProject)
	mux.HandleFunc("GET /v1/", s.serveAccess)
	s.Server = httptest.NewServer(mux)
	return s
}

// clearedEnv is every variable Application Default Credentials read.
var clearedEnv = []string{"GOOGLE_APPLICATION_CREDENTIALS", "GCE_METADATA_HOST", "GCE_METADATA_IP", "CLOUDSDK_CONFIG"}

// UseCredentialsFile points Application Default Credentials at a
// credentials file whose token endpoint is this fake, and hides any
// gcloud credentials of the developer's.
func (s *Server) UseCredentialsFile(t testing.TB) {
	t.Helper()
	s.isolate(t)
	file := filepath.Join(t.TempDir(), "adc.json")
	raw, _ := json.Marshal(map[string]string{"type": "authorized_user", "client_id": "c", "client_secret": "s",
		"refresh_token": RefreshToken, "token_uri": s.URL + "/token"})
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", file)
}

// UseMetadataServer points Application Default Credentials at this fake
// as the metadata server, as on GKE with Workload Identity Federation.
func (s *Server) UseMetadataServer(t testing.TB) {
	t.Helper()
	s.isolate(t)
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(s.URL, "http://"))
}

func (s *Server) isolate(t testing.TB) {
	for _, name := range clearedEnv {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", t.TempDir())
}

// Add stores value as the next version of name and returns its number.
func (s *Server) Add(name, value string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	sec := s.secrets[name]
	if sec == nil {
		sec = &secret{aliases: map[string]int{}}
		s.secrets[name] = sec
	}
	sec.versions = append(sec.versions, value)
	return len(sec.versions)
}

// Alias points alias at version n of name.
func (s *Server) Alias(name, alias string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secrets[name].aliases[alias] = n
}

// RevokeTokens makes every issued token invalid.
func (s *Server) RevokeTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = map[string]bool{}
}

// Issued counts tokens issued.
func (s *Server) Issued() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issued
}

func (s *Server) issue(w http.ResponseWriter) {
	if s.DenyTokens {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	s.issued++
	tok := fmt.Sprintf("ya29.test-%d", s.issued)
	s.tokens[tok] = true
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": s.TokenTTL})
}

func (s *Server) serveRefresh(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != RefreshToken {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	s.issue(w)
}

func (s *Server) serveMetadataToken(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Metadata-Flavor") != "Google" {
		http.Error(w, "missing Metadata-Flavor", http.StatusForbidden)
		return
	}
	s.issue(w)
}

func (s *Server) serveProject(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Metadata-Flavor") != "Google" {
		http.Error(w, "missing Metadata-Flavor", http.StatusForbidden)
		return
	}
	_, _ = w.Write([]byte(s.Project))
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": status, "status": code, "message": msg}})
}

func (s *Server) serveAccess(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
		fail(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Request had invalid authentication credentials.")
		return
	}
	name, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/v1/"), ":access")
	i := strings.LastIndex(name, "/versions/")
	if !ok || i < 0 {
		fail(w, http.StatusNotFound, "NOT_FOUND", "unknown method")
		return
	}
	secretName, ver := name[:i], name[i+len("/versions/"):]
	if strings.Contains(secretName, "/secrets/denied") {
		fail(w, http.StatusForbidden, "PERMISSION_DENIED", "Permission 'secretmanager.versions.access' denied")
		return
	}
	sec := s.secrets[secretName]
	if sec == nil {
		fail(w, http.StatusNotFound, "NOT_FOUND", "Secret ["+secretName+"] not found or has no versions.")
		return
	}
	n, err := strconv.Atoi(ver)
	switch {
	case ver == "latest":
		n = len(sec.versions)
	case err != nil:
		n = sec.aliases[ver]
	}
	if n < 1 || n > len(sec.versions) {
		fail(w, http.StatusNotFound, "NOT_FOUND", "Secret Version ["+name+"] not found.")
		return
	}
	data := []byte(sec.versions[n-1])
	sum := crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli))
	if s.CorruptChecksum {
		sum++
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":    fmt.Sprintf("%s/versions/%d", secretName, n),
		"payload": map[string]any{"data": data, "dataCrc32c": strconv.FormatUint(uint64(sum), 10)},
	})
}
