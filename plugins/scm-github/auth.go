package scmgithub

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// credentials supplies tokens for one repository.
type credentials interface {
	// apiToken authenticates the provider's own API calls on repo.
	apiToken(ctx context.Context, repo repoPath) (string, error)
	// pushToken is handed to a runner to fetch and push repo.
	pushToken(ctx context.Context, repo repoPath, ttl time.Duration) (scm.Token, error)
}

// tokenAuth uses one configured token for everything.
type tokenAuth struct {
	token plugin.SecretVar
	now   func() time.Time
}

func (a tokenAuth) apiToken(ctx context.Context, _ repoPath) (string, error) {
	v, err := a.token.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("scm github: token: %w", err)
	}
	return v, nil
}

func (a tokenAuth) pushToken(ctx context.Context, repo repoPath, ttl time.Duration) (scm.Token, error) {
	v, err := a.apiToken(ctx, repo)
	if err != nil {
		return scm.Token{}, err
	}
	return scm.Token{Value: v, ExpiresAt: a.now().Add(ttl)}, nil
}

// Installation token permissions (ADR 0028, 0029, 0035, 0060). The provider
// reads code and a commit's workflow runs, writes pull requests, replies on
// issues and writes its check runs; a runner only reads and pushes code, so
// an agent's credential cannot open, approve or merge pull requests or
// report checks.
var (
	apiPermissions = map[string]string{"contents": "read", "pull_requests": "write", "issues": "write", "actions": "read",
		"checks": "write"}
	pushPermissions = map[string]string{"contents": "write"}
)

const (
	jwtLifetime = 9 * time.Minute  // GitHub allows at most ten
	clockSkew   = 60 * time.Second // iat in the past, for clock drift
	tokenMargin = 5 * time.Minute  // renew cached tokens this long before expiry
)

// appAuth authenticates as a GitHub App installation.
type appAuth struct {
	api    *client
	id     int64
	keyVar plugin.SecretVar
	now    func() time.Time
	mu     sync.Mutex
	// key is keyVar parsed; keySum is the sha256 of the PEM it came from,
	// so a rotated key is parsed again.
	key    *rsa.PrivateKey
	keySum [sha256.Size]byte
	inst   map[string]int64     // repo → installation id
	cache  map[string]scm.Token // repo → API token
}

func newAppAuth(ctx context.Context, api *client, id int64, keyVar plugin.SecretVar, now func() time.Time) (*appAuth, error) {
	a := &appAuth{api: api, id: id, keyVar: keyVar, now: now, inst: map[string]int64{}, cache: map[string]scm.Token{}}
	if _, err := a.signingKey(ctx); err != nil {
		return nil, err
	}
	return a, nil
}

// signingKey returns the App's current private key.
func (a *appAuth) signingKey(ctx context.Context) (*rsa.PrivateKey, error) {
	pemKey, err := a.keyVar.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("scm github: the App private key: %w", err)
	}
	sum := sha256.Sum256([]byte(pemKey))
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.key != nil && sum == a.keySum {
		return a.key, nil
	}
	key, err := parseKey(pemKey)
	if err != nil {
		return nil, err
	}
	a.key, a.keySum = key, sum
	return key, nil
}

// parseKey reads a PKCS#1 or PKCS#8 RSA key. Keys pasted into a single
// line with literal "\n" are accepted too.
func parseKey(s string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		block, _ = pem.Decode([]byte(strings.ReplaceAll(s, `\n`, "\n")))
	}
	if block == nil {
		return nil, errors.New("scm github: the App private key is not PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("scm github: the App private key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("scm github: the App private key is not an RSA key")
	}
	return rk, nil
}

// jwt signs a token that authenticates as the App itself.
func (a *appAuth) jwt(ctx context.Context) (string, error) {
	key, err := a.signingKey(ctx)
	if err != nil {
		return "", err
	}
	now := a.now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{"iat": now.Add(-clockSkew).Unix(), "exp": now.Add(jwtLifetime).Unix(),
		"iss": strconv.FormatInt(a.id, 10)})
	if err != nil {
		return "", fmt.Errorf("scm github: jwt claims: %w", err)
	}
	signing := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("scm github: sign jwt: %w", err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// installation finds the App's installation on repo.
func (a *appAuth) installation(ctx context.Context, repo repoPath) (int64, error) {
	a.mu.Lock()
	id, ok := a.inst[repo.String()]
	a.mu.Unlock()
	if ok {
		return id, nil
	}
	jwt, err := a.jwt(ctx)
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err = a.api.call(ctx, http.MethodGet, repo.api()+"/installation", nil, jwt, nil, &out)
	if isStatus(err, http.StatusNotFound) {
		return 0, fmt.Errorf("scm github: App %d is not installed on %s: %w", a.id, repo, scm.ErrNotFound)
	}
	if err != nil {
		return 0, err
	}
	a.mu.Lock()
	a.inst[repo.String()] = out.ID
	a.mu.Unlock()
	return out.ID, nil
}

// mint creates an installation token for repo alone with perms.
func (a *appAuth) mint(ctx context.Context, repo repoPath, perms map[string]string) (scm.Token, error) {
	id, err := a.installation(ctx, repo)
	if err != nil {
		return scm.Token{}, err
	}
	jwt, err := a.jwt(ctx)
	if err != nil {
		return scm.Token{}, err
	}
	in := map[string]any{"repositories": []string{repo.name}, "permissions": perms}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	path := "/app/installations/" + strconv.FormatInt(id, 10) + "/access_tokens"
	if err := a.api.call(ctx, http.MethodPost, path, nil, jwt, in, &out); err != nil {
		return scm.Token{}, err
	}
	return scm.Token{Value: out.Token, ExpiresAt: out.ExpiresAt}, nil
}

func (a *appAuth) apiToken(ctx context.Context, repo repoPath) (string, error) {
	a.mu.Lock()
	t, ok := a.cache[repo.String()]
	a.mu.Unlock()
	if ok && a.now().Add(tokenMargin).Before(t.ExpiresAt) {
		return t.Value, nil
	}
	t, err := a.mint(ctx, repo, apiPermissions)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.cache[repo.String()] = t
	a.mu.Unlock()
	return t.Value, nil
}

// pushToken mints a fresh token per lease. GitHub fixes its lifetime at
// one hour, so ttl is not used.
func (a *appAuth) pushToken(ctx context.Context, repo repoPath, _ time.Duration) (scm.Token, error) {
	return a.mint(ctx, repo, pushPermissions)
}
