package authn

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"golang.org/x/oauth2"
)

// Paths under AuthPrefix; all are public (they establish identity).
const (
	AuthPrefix   = "/auth/"
	flowCookie   = "bloomery_oidc"
	flowTTL      = 10 * time.Minute
	maxLoginBody = 4 << 10
)

// DefaultClientSecretEnv holds the OIDC client secret unless
// clientSecretEnv names another variable.
const DefaultClientSecretEnv = "BLOOMERY_OIDC_CLIENT_SECRET"

// OIDCConfig configures sign-in with an OpenID Connect provider (DESIGN
// §11.1): authorization code flow with PKCE.
type OIDCConfig struct {
	Issuer   string `yaml:"issuer" json:"issuer"`
	ClientID string `yaml:"clientId" json:"clientId"`
	// ClientSecretEnv names the client secret (ADR 0038); public clients
	// (PKCE only) leave it unset.
	ClientSecretEnv string `yaml:"clientSecretEnv" json:"clientSecretEnv"`
	// RedirectURL is this server's /auth/callback as the provider sees it.
	RedirectURL string   `yaml:"redirectUrl" json:"redirectUrl"`
	Scopes      []string `yaml:"scopes" json:"scopes"`
	// UsernameClaim is the ID token claim used as the user id in
	// resources (default preferred_username).
	UsernameClaim string `yaml:"usernameClaim" json:"usernameClaim"`
	// GroupsClaim names the claim listing the user's groups (ADR 0043);
	// unset, groups are not read. When the ID token lacks it the userinfo
	// endpoint is asked.
	GroupsClaim string `yaml:"groupsClaim" json:"groupsClaim"`
	// GroupsMaxAge is how long groups seen at a sign-in count (default
	// 24h): a membership removed in the provider ends within it.
	GroupsMaxAge time.Duration `yaml:"groupsMaxAge" json:"groupsMaxAge"`
}

// WebConfig configures the /auth/ endpoints.
type WebConfig struct {
	Credentials *Credentials
	Users       *Users
	OIDC        *OIDCConfig
	// TokenLogin lets a browser sign in by pasting a users-file or personal
	// API token (dev; off by default in production).
	TokenLogin bool
	// Secrets reads the OIDC client secret at each sign-in, so a rotated
	// secret needs no restart; nil reads the environment.
	Secrets plugin.Secrets
	Log     *slog.Logger
}

// Web serves sign-in, sign-out and the login options under /auth/.
type Web struct {
	cfg      WebConfig
	oauth    *oauth2.Config // without the client secret
	secret   plugin.SecretVar
	verifier *oidc.IDTokenVerifier
	provider *oidc.Provider
	claim    string
	secure   bool
}

// NewWeb discovers the OIDC provider when one is configured.
func NewWeb(ctx context.Context, cfg WebConfig) (*Web, error) {
	if cfg.Credentials == nil {
		return nil, errors.New("auth web: sessions need a database")
	}
	w := &Web{cfg: cfg}
	if c := cfg.OIDC; c != nil {
		if c.Issuer == "" || c.ClientID == "" || c.RedirectURL == "" {
			return nil, errors.New("auth.oidc: issuer, clientId and redirectUrl are required")
		}
		p, err := oidc.NewProvider(ctx, c.Issuer)
		if err != nil {
			return nil, fmt.Errorf("auth.oidc: discover %s: %w", c.Issuer, err)
		}
		scopes := c.Scopes
		if len(scopes) == 0 {
			scopes = []string{oidc.ScopeOpenID, "profile", "email"}
		}
		w.oauth = &oauth2.Config{ClientID: c.ClientID, Endpoint: p.Endpoint(), RedirectURL: c.RedirectURL, Scopes: scopes}
		w.secret = plugin.Host{Secrets: cfg.Secrets}.Var(orDefault(c.ClientSecretEnv, DefaultClientSecretEnv))
		if _, err := w.clientSecret(ctx); err != nil {
			return nil, err
		}
		if c.GroupsMaxAge < 0 {
			return nil, errors.New("auth.oidc: groupsMaxAge must not be negative")
		}
		w.verifier = p.Verifier(&oidc.Config{ClientID: c.ClientID})
		w.provider = p
		w.claim = orDefault(c.UsernameClaim, "preferred_username")
		w.secure = strings.HasPrefix(c.RedirectURL, "https://")
	}
	return w, nil
}

// clientSecret is the current client secret; "" for a public client.
func (w *Web) clientSecret(ctx context.Context) (string, error) {
	v, err := w.secret.Get(ctx)
	if errors.Is(err, plugin.ErrSecretNotSet) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("auth.oidc: client secret: %w", err)
	}
	return v, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// ServeHTTP routes /auth/ requests.
func (w *Web) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == AuthPrefix+"config" && r.Method == http.MethodGet:
		writeJSON(rw, http.StatusOK, map[string]any{"oidc": w.oauth != nil, "tokenLogin": w.cfg.TokenLogin})
	case r.URL.Path == AuthPrefix+"login" && r.Method == http.MethodGet && w.oauth != nil:
		w.login(rw, r)
	case r.URL.Path == AuthPrefix+"callback" && r.Method == http.MethodGet && w.oauth != nil:
		w.callback(rw, r)
	case r.URL.Path == AuthPrefix+"token" && r.Method == http.MethodPost && w.cfg.TokenLogin:
		w.tokenLogin(rw, r)
	case r.URL.Path == AuthPrefix+"logout" && r.Method == http.MethodPost:
		w.logout(rw, r)
	default:
		http.NotFound(rw, r)
	}
}

// flow is what the browser carries between login and callback.
type flow struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	Nonce    string `json:"n"`
	Next     string `json:"x"`
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// safeNext keeps redirects on this site: a path, never "//host" or a URL.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

func (w *Web) login(rw http.ResponseWriter, r *http.Request) {
	f := flow{State: random(), Verifier: oauth2.GenerateVerifier(), Nonce: random(), Next: safeNext(r.URL.Query().Get("next"))}
	raw, _ := json.Marshal(f)
	http.SetCookie(rw, &http.Cookie{Name: flowCookie, Value: base64.RawURLEncoding.EncodeToString(raw), Path: AuthPrefix,
		MaxAge: int(flowTTL / time.Second), HttpOnly: true, Secure: w.secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(rw, r, w.oauth.AuthCodeURL(f.State, oauth2.S256ChallengeOption(f.Verifier), oidc.Nonce(f.Nonce)), http.StatusFound)
}

func (w *Web) callback(rw http.ResponseWriter, r *http.Request) {
	fail := func(status int, msg string, err error) {
		w.cfg.Log.WarnContext(r.Context(), "oidc sign-in failed", "reason", msg, "error", err)
		http.Error(rw, "sign-in failed: "+msg, status)
	}
	c, err := r.Cookie(flowCookie)
	if err != nil {
		fail(http.StatusBadRequest, "no sign-in in progress", err)
		return
	}
	http.SetCookie(rw, &http.Cookie{Name: flowCookie, Path: AuthPrefix, MaxAge: -1, HttpOnly: true, Secure: w.secure})
	var f flow
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err == nil {
		err = json.Unmarshal(raw, &f)
	}
	q := r.URL.Query()
	if err != nil || f.State == "" || q.Get("state") != f.State {
		fail(http.StatusBadRequest, "state mismatch", err)
		return
	}
	if e := q.Get("error"); e != "" {
		fail(http.StatusUnauthorized, "provider: "+e, nil)
		return
	}
	oauth := *w.oauth
	if oauth.ClientSecret, err = w.clientSecret(r.Context()); err != nil {
		fail(http.StatusServiceUnavailable, "client secret", err)
		return
	}
	tok, err := oauth.Exchange(r.Context(), q.Get("code"), oauth2.VerifierOption(f.Verifier))
	if err != nil {
		fail(http.StatusUnauthorized, "code exchange", err)
		return
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok {
		fail(http.StatusUnauthorized, "no id_token", nil)
		return
	}
	idt, err := w.verifier.Verify(r.Context(), rawID)
	if err != nil {
		fail(http.StatusUnauthorized, "id_token", err)
		return
	}
	if idt.Nonce != f.Nonce {
		fail(http.StatusUnauthorized, "nonce mismatch", nil)
		return
	}
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		fail(http.StatusUnauthorized, "claims", err)
		return
	}
	user, _ := claims[w.claim].(string)
	user = strings.ToLower(strings.TrimSpace(user))
	if !idPattern.MatchString(user) {
		fail(http.StatusForbidden, fmt.Sprintf("claim %s is not a valid user id", w.claim), nil)
		return
	}
	if blocked, err := w.cfg.Credentials.Blocked(r.Context(), user); err != nil {
		fail(http.StatusInternalServerError, "deactivation check", err)
		return
	} else if blocked {
		fail(http.StatusForbidden, "this user was deactivated by the identity provider", nil)
		return
	}
	groups, err := w.groups(r.Context(), user, claims, tok)
	if err != nil {
		fail(http.StatusForbidden, "groups claim", err)
		return
	}
	if err := w.syncGroups(r.Context(), user, groups); err != nil {
		fail(http.StatusInternalServerError, "groups", err)
		return
	}
	if err := w.startSession(rw, r, user, "oidc"); err != nil {
		fail(http.StatusInternalServerError, "session", err)
		return
	}
	http.Redirect(rw, r, f.Next, http.StatusFound)
}

func (w *Web) tokenLogin(rw http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || !originMatches(r) {
		http.Error(rw, "forbidden", http.StatusForbidden)
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxLoginBody)).Decode(&in); err != nil {
		http.Error(rw, "bad request", http.StatusBadRequest)
		return
	}
	probe := r.Clone(r.Context())
	probe.Header = http.Header{"Authorization": {"Bearer " + strings.TrimSpace(in.Token)}}
	a := Auth{Users: w.cfg.Users, Credentials: w.cfg.Credentials}
	user, _, ok := a.Authenticate(probe)
	if !ok {
		writeJSON(rw, http.StatusUnauthorized, map[string]any{"code": "unauthenticated", "message": "invalid token"})
		return
	}
	if err := w.startSession(rw, r, user, "token"); errors.Is(err, ErrBlocked) {
		writeJSON(rw, http.StatusForbidden, map[string]any{"code": "permission_denied", "message": err.Error()})
		return
	} else if err != nil {
		w.cfg.Log.ErrorContext(r.Context(), "token sign-in", "error", err)
		http.Error(rw, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]any{"user": user})
}

func (w *Web) logout(rw http.ResponseWriter, r *http.Request) {
	if !originMatches(r) {
		http.Error(rw, "forbidden", http.StatusForbidden)
		return
	}
	if c, err := r.Cookie(SessionCookie); err == nil {
		if err := w.cfg.Credentials.RevokeSession(r.Context(), c.Value); err != nil {
			w.cfg.Log.ErrorContext(r.Context(), "sign out", "error", err)
		}
	}
	http.SetCookie(rw, &http.Cookie{Name: SessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: w.secureFor(r), SameSite: http.SameSiteLaxMode})
	rw.WriteHeader(http.StatusNoContent)
}

func (w *Web) secureFor(r *http.Request) bool {
	return w.secure || r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// groups are the groups this sign-in shows for user (ADR 0043); nil when
// groups are not configured.
func (w *Web) groups(ctx context.Context, user string, claims map[string]any, tok *oauth2.Token) ([]string, error) {
	c := w.cfg.OIDC
	if c.GroupsClaim == "" {
		return nil, nil
	}
	groups, ok, err := groupsClaim(claims, c.GroupsClaim)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Providers leave the claim out for a user in no groups, or put it
		// in userinfo only. Without an answer there the user has no groups:
		// groups only grant roles, so this fails safe.
		if groups, err = w.userinfoGroups(ctx, tok); err != nil {
			w.cfg.Log.WarnContext(ctx, "groups claim not in the ID token or userinfo", "user", user, "claim", c.GroupsClaim, "error", err)
			groups = nil
		}
	}
	return groups, nil
}

// syncGroups stores user's groups for groupsMaxAge.
func (w *Web) syncGroups(ctx context.Context, user string, groups []string) error {
	c := w.cfg.OIDC
	if c.GroupsClaim == "" {
		return nil
	}
	maxAge := c.GroupsMaxAge
	if maxAge == 0 {
		maxAge = DefaultGroupsMaxAge
	}
	dropped, err := w.cfg.Credentials.SyncGroups(ctx, user, GroupSourceOIDC, groups, w.cfg.Credentials.now().Add(maxAge))
	if dropped > 0 {
		w.cfg.Log.WarnContext(ctx, "too many groups at sign-in; the rest are ignored", "user", user, "kept", MaxGroups, "dropped", dropped)
	}
	return err
}

func (w *Web) userinfoGroups(ctx context.Context, tok *oauth2.Token) ([]string, error) {
	info, err := w.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
	if err != nil {
		return nil, fmt.Errorf("userinfo: %w", err)
	}
	var claims map[string]any
	if err := info.Claims(&claims); err != nil {
		return nil, fmt.Errorf("userinfo claims: %w", err)
	}
	groups, _, err := groupsClaim(claims, w.cfg.OIDC.GroupsClaim)
	return groups, err
}

func (w *Web) startSession(rw http.ResponseWriter, r *http.Request, user, method string) error {
	id, exp, err := w.cfg.Credentials.CreateSession(r.Context(), user, method)
	if err != nil {
		return err
	}
	http.SetCookie(rw, &http.Cookie{Name: SessionCookie, Value: id, Path: "/", Expires: exp, HttpOnly: true,
		Secure: w.secureFor(r), SameSite: http.SameSiteLaxMode})
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
