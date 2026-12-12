// Package awstest is an in-memory AWS Secrets Manager for tests: it
// serves GetSecretValue with version stages and ids, checks every
// request's SigV4 signature, and stands in for the container credentials
// endpoint that EKS Pod Identity and ECS provide.
package awstest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// credentialEnv is every variable the AWS credential chain reads.
var credentialEnv = []string{
	"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN",
	"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_ARN", "AWS_ROLE_SESSION_NAME",
	"AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
	"AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
	"AWS_REGION", "AWS_DEFAULT_REGION",
}

// ClearEnv unsets the AWS credential and region variables for t, so a
// developer's own AWS setup cannot leak into a test.
func ClearEnv(t testing.TB) {
	t.Helper()
	for _, name := range credentialEnv {
		t.Setenv(name, "")
	}
}

// UseKey clears the environment and puts key in it, as static keys.
func UseKey(t testing.TB, key Key) {
	t.Helper()
	ClearEnv(t)
	t.Setenv("AWS_ACCESS_KEY_ID", key.ID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", key.Secret)
	t.Setenv("AWS_SESSION_TOKEN", key.SessionToken)
}

// Key is an access key the fake accepts.
type Key struct {
	ID, Secret, SessionToken string
}

// Server is a fake Secrets Manager in one region.
type Server struct {
	*httptest.Server
	Region string

	mu       sync.Mutex
	keys     map[string]Key
	secrets  map[string]*secret
	requests int
	// container credentials
	podToken    string
	podKey      Key
	podRequests int
}

type secret struct {
	versions []version // oldest first
	stages   map[string]string
	binary   bool
}

type version struct {
	id, value string
}

// New starts a fake in region that accepts key.
func New(region string, key Key) *Server {
	s := &Server{Region: region, keys: map[string]Key{key.ID: key}, secrets: map[string]*secret{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /", s.serveAPI)
	mux.HandleFunc("GET /pod-identity", s.servePodIdentity)
	s.Server = httptest.NewServer(mux)
	return s
}

// Put stores value as a new version of name, moving AWSCURRENT to it and
// AWSPREVIOUS to the version that was current. It returns the version id.
func (s *Server) Put(name, value string) string {
	return s.put(name, value, false)
}

// PutBinary is Put for a secret kept in SecretBinary.
func (s *Server) PutBinary(name, value string) string {
	return s.put(name, value, true)
}

func (s *Server) put(name, value string, binary bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sec := s.secrets[name]
	if sec == nil {
		sec = &secret{stages: map[string]string{}}
		s.secrets[name] = sec
	}
	id := fmt.Sprintf("v%02d-%s", len(sec.versions)+1, strings.Repeat("0", 30))
	sec.versions = append(sec.versions, version{id: id, value: value})
	sec.binary = binary
	if cur, ok := sec.stages["AWSCURRENT"]; ok {
		sec.stages["AWSPREVIOUS"] = cur
	}
	sec.stages["AWSCURRENT"] = id
	return id
}

// Label attaches stage to version id of name (AWSPENDING, a custom label).
func (s *Server) Label(name, stage, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secrets[name].stages[stage] = id
}

// RotateKey replaces the accepted keys with key: requests signed with an
// older one are refused as AWS refuses expired session credentials.
func (s *Server) RotateKey(key Key) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = map[string]Key{key.ID: key}
}

// ServePodIdentity makes GET /pod-identity answer as the EKS Pod Identity
// agent does: key, to a request carrying token.
func (s *Server) ServePodIdentity(token string, key Key) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.podToken, s.podKey = token, key
}

// Requests counts signed API requests that were accepted; PodRequests
// counts credential requests.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// PodRequests counts requests to the container credentials endpoint.
func (s *Server) PodRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.podRequests
}

func (s *Server) servePodIdentity(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.podRequests++
	if s.podToken == "" || r.Header.Get("Authorization") != s.podToken {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{
		"AccessKeyId": s.podKey.ID, "SecretAccessKey": s.podKey.Secret, "Token": s.podKey.SessionToken,
		"Expiration": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": msg})
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "InvalidRequestException", err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if status, code, msg := s.verify(r, body); code != "" {
		fail(w, status, code, msg)
		return
	}
	s.requests++
	if r.Header.Get("X-Amz-Target") != "secretsmanager.GetSecretValue" || r.Header.Get("Content-Type") != "application/x-amz-json-1.1" {
		fail(w, http.StatusBadRequest, "UnknownOperationException", "not GetSecretValue")
		return
	}
	var in struct{ SecretId, VersionId, VersionStage string } //nolint:revive // AWS field names
	if err := json.Unmarshal(body, &in); err != nil {
		fail(w, http.StatusBadRequest, "SerializationException", "bad body")
		return
	}
	sec := s.secrets[in.SecretId]
	if strings.HasPrefix(in.SecretId, "arn:") { // ARNs end with the name and a random suffix
		for name, v := range s.secrets {
			if strings.HasSuffix(in.SecretId, ":secret:"+name+"-AbCdEf") {
				sec = v
			}
		}
	}
	if strings.HasPrefix(in.SecretId, "denied/") {
		fail(w, http.StatusBadRequest, "AccessDeniedException", "not authorized to perform secretsmanager:GetSecretValue")
		return
	}
	if sec == nil {
		fail(w, http.StatusBadRequest, "ResourceNotFoundException", "Secrets Manager can't find the specified secret.")
		return
	}
	id := in.VersionId
	if id == "" {
		id = sec.stages[orDefault(in.VersionStage, "AWSCURRENT")]
	} else if in.VersionStage != "" && sec.stages[in.VersionStage] != id {
		fail(w, http.StatusBadRequest, "InvalidParameterException", "version id and stage differ")
		return
	}
	for _, v := range sec.versions {
		if v.id != id {
			continue
		}
		var stages []string
		for st, sid := range sec.stages {
			if sid == id {
				stages = append(stages, st)
			}
		}
		out := map[string]any{"Name": in.SecretId, "VersionId": id, "VersionStages": stages}
		if sec.binary {
			out["SecretBinary"] = []byte(v.value)
		} else {
			out["SecretString"] = v.value
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	fail(w, http.StatusBadRequest, "ResourceNotFoundException", "Secrets Manager can't find the specified secret value for VersionId or VersionStage")
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// verify checks a SigV4 signature the way AWS does, from the request as
// received.
func (s *Server) verify(r *http.Request, body []byte) (int, string, string) {
	auth := r.Header.Get("Authorization")
	const algo = "AWS4-HMAC-SHA256 "
	if !strings.HasPrefix(auth, algo) {
		return http.StatusBadRequest, "MissingAuthenticationTokenException", "missing signature"
	}
	parts := map[string]string{}
	for _, p := range strings.Split(strings.TrimPrefix(auth, algo), ", ") {
		k, v, _ := strings.Cut(p, "=")
		parts[k] = v
	}
	scope := strings.Split(parts["Credential"], "/") // id/date/region/service/aws4_request
	if len(scope) != 5 || scope[4] != "aws4_request" {
		return http.StatusBadRequest, "IncompleteSignature", "bad credential scope"
	}
	key, ok := s.keys[scope[0]]
	if !ok {
		return http.StatusForbidden, "UnrecognizedClientException", "The security token included in the request is invalid."
	}
	if scope[2] != s.Region || scope[3] != "secretsmanager" {
		return http.StatusBadRequest, "InvalidSignatureException", "credential should be scoped to " + s.Region + "/secretsmanager"
	}
	if r.Header.Get("X-Amz-Security-Token") != key.SessionToken {
		return http.StatusForbidden, "UnrecognizedClientException", "The security token included in the request is invalid."
	}
	date := r.Header.Get("X-Amz-Date")
	if !strings.HasPrefix(date, scope[1]) {
		return http.StatusBadRequest, "InvalidSignatureException", "date does not match scope"
	}
	signed := strings.Split(parts["SignedHeaders"], ";")
	if !sort.StringsAreSorted(signed) || !contains(signed, "host") || !contains(signed, "x-amz-date") {
		return http.StatusBadRequest, "InvalidSignatureException", "host and x-amz-date must be signed"
	}
	var canon strings.Builder
	for _, h := range signed {
		v := r.Header.Get(h)
		if h == "host" {
			v = r.Host
		}
		canon.WriteString(h + ":" + strings.TrimSpace(v) + "\n")
	}
	payload := sha256.Sum256(body)
	request := strings.Join([]string{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, canon.String(),
		parts["SignedHeaders"], hex.EncodeToString(payload[:])}, "\n")
	reqSum := sha256.Sum256([]byte(request))
	toSign := strings.Join([]string{"AWS4-HMAC-SHA256", date, strings.Join(scope[1:], "/"), hex.EncodeToString(reqSum[:])}, "\n")
	k := mac([]byte("AWS4"+key.Secret), scope[1])
	for _, part := range scope[2:] {
		k = mac(k, part)
	}
	if !hmac.Equal([]byte(hex.EncodeToString(mac(k, toSign))), []byte(parts["Signature"])) {
		return http.StatusBadRequest, "InvalidSignatureException", "The request signature we calculated does not match the signature you provided."
	}
	return 0, "", ""
}

func mac(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
