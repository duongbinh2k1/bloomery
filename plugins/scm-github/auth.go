package scmgithub

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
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
	// revoke revokes a push token by its scm.Token.ID (ADR 0070).
	revoke(ctx context.Context, tokenID string) error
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

// revoke does nothing: the configured token has no ID and must outlive
// the lease.
func (tokenAuth) revoke(context.Context, string) error { return nil }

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
	// pushed are the push tokens this instance minted, by ID, until they
	// expire: GitHub revokes an installation token only when called with
	// it (ADR 0070). A revoked token keeps its entry, with no value.
	pushed map[string]string
}

func newAppAuth(ctx context.Context, api *client, id int64, keyVar plugin.SecretVar, now func() time.Time) (*appAuth, error) {
	a := &appAuth{api: api, id: id, keyVar: keyVar, now: now, inst: map[string]int64{}, cache: map[string]scm.Token{},
		pushed: map[string]string{}}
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
// one hour, so ttl is not used. Its ID is not derived from the token: it
// is the token's expiry and a random part, and this instance remembers
// which token it names.
func (a *appAuth) pushToken(ctx context.Context, repo repoPath, _ time.Duration) (scm.Token, error) {
	t, err := a.mint(ctx, repo, pushPermissions)
	if err != nil {
		return scm.Token{}, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return scm.Token{}, fmt.Errorf("scm github: token id: %w", err)
	}
	t.ID = strconv.FormatInt(t.ExpiresAt.Unix(), 10) + "-" + hex.EncodeToString(nonce[:])
	a.mu.Lock()
	defer a.mu.Unlock()
	a.forgetExpired()
	a.pushed[t.ID] = t.Value
	return t, nil
}

// revoke revokes a push token this instance minted, with the token itself
// (DELETE /installation/token). GitHub refuses a token revoked or expired
// with 401, which counts as revoked. A token minted by another instance
// cannot be revoked here: ErrTokenNotHeld, unless it has expired.
func (a *appAuth) revoke(ctx context.Context, tokenID string) error {
	if tokenID == "" {
		return nil
	}
	expiry, _, ok := strings.Cut(tokenID, "-")
	unix, err := strconv.ParseInt(expiry, 10, 64)
	if !ok || err != nil {
		return fmt.Errorf("scm github: token id %q is not one this provider issues", tokenID)
	}
	if !a.now().Before(time.Unix(unix, 0)) {
		return nil
	}
	a.mu.Lock()
	value, held := a.pushed[tokenID]
	a.mu.Unlock()
	switch {
	case !held:
		return fmt.Errorf("scm github: installation token %s: %w", tokenID, scm.ErrTokenNotHeld)
	case value == "":
		return nil
	}
	err = a.api.call(ctx, http.MethodDelete, "/installation/token", nil, value, nil, nil)
	if err != nil && !isStatus(err, http.StatusUnauthorized) {
		return err
	}
	a.mu.Lock()
	a.pushed[tokenID] = ""
	a.mu.Unlock()
	return nil
}

// forgetExpired drops the push tokens past their expiry. The caller holds
// a.mu.
func (a *appAuth) forgetExpired() {
	now := a.now().Unix()
	for id := range a.pushed {
		expiry, _, _ := strings.Cut(id, "-")
		if unix, err := strconv.ParseInt(expiry, 10, 64); err != nil || unix <= now {
			delete(a.pushed, id)
		}
	}
}
