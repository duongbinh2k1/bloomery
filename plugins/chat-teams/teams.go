// Package teams is the builtin chat provider for Microsoft Teams (ADR
// 0062): a Bot Framework bot posts approval requests to a channel as
// Adaptive Cards with Action.Execute buttons, reads the people's answers
// from Bot Connector activities, and links identities when someone sends
// it `link <code>`.
package teams

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// Name is the provider's name in server configuration.
const Name = "teams"

// Defaults.
const (
	// DefaultServiceURL is the public global Bot Connector endpoint for
	// Teams; sovereign clouds configure theirs.
	DefaultServiceURL = "https://smba.trafficmanager.net/teams/"
	// DefaultOpenIDURL is the Bot Connector's OpenID metadata, which names
	// the keys that sign the tokens on inbound activities.
	DefaultOpenIDURL      = "https://login.botframework.com/v1/.well-known/openidconfiguration"
	DefaultAppPasswordEnv = "TEAMS_APP_PASSWORD"
	defaultTokenURL       = "https://login.microsoftonline.com/%s/oauth2/v2.0/token"
	connectorScope        = "https://api.botframework.com/.default"
	defaultTimeout        = 10 * time.Second
	maxBody               = 1 << 20
	// tokenMargin renews an access token this long before it expires.
	tokenMargin = 5 * time.Minute
)

func init() {
	chat.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (chat.Provider, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the provider for one bot registration in one tenant.
// The app password is named and read through the host each time a token
// is fetched (ADR 0038).
type Config struct {
	// AppID is the bot's Microsoft App ID: the audience of inbound tokens
	// and the client id of outbound ones. Required.
	AppID string `json:"appID"`
	// TenantID is the Microsoft Entra tenant the bot serves. Inbound
	// activities from another tenant are refused, because Teams user ids
	// are linked without a tenant (ADR 0062). Required.
	TenantID string `json:"tenantID"`
	// AppPasswordEnv names the variable holding the app's client secret.
	// Default TEAMS_APP_PASSWORD.
	AppPasswordEnv string `json:"appPasswordEnv,omitempty"`
	// ServiceURL is the Bot Connector base messages are posted to
	// (default the public global one).
	ServiceURL string `json:"serviceURL,omitempty"`
	// TokenURL is the OAuth token endpoint (default the tenant's
	// login.microsoftonline.com endpoint; a multi-tenant registration
	// uses the botframework.com tenant).
	TokenURL string `json:"tokenURL,omitempty"`
	// OpenIDURL is the Bot Connector's OpenID metadata (tests point it at
	// a fake).
	OpenIDURL string `json:"openIDURL,omitempty"`
	Timeout   string `json:"timeout,omitempty"`
}

// Provider implements chat.Provider for one Teams bot.
type Provider struct {
	appID    string
	tenantID string
	service  string // with a trailing slash
	tokenURL string
	openID   string
	password plugin.SecretVar
	http     *http.Client
	now      func() time.Time

	tokenMu sync.Mutex
	token   string
	expires time.Time

	verifierMu sync.Mutex
	verifier   *tokenVerifier
}

// New checks c and that the app password is set. It makes no network
// call: the token and the signing keys are fetched on first use.
func New(ctx context.Context, c Config, host plugin.Host) (*Provider, error) {
	if c.AppID == "" || c.TenantID == "" {
		return nil, errors.New("chat teams: appID and tenantID are required")
	}
	c.ServiceURL = orDefault(c.ServiceURL, DefaultServiceURL)
	c.TokenURL = orDefault(c.TokenURL, fmt.Sprintf(defaultTokenURL, url.PathEscape(c.TenantID)))
	c.OpenIDURL = orDefault(c.OpenIDURL, DefaultOpenIDURL)
	for _, u := range []struct{ name, value string }{
		{"serviceURL", c.ServiceURL}, {"tokenURL", c.TokenURL}, {"openIDURL", c.OpenIDURL}} {
		if !httpURL(u.value) {
			return nil, fmt.Errorf("chat teams: %s %q must be an http(s) URL", u.name, u.value)
		}
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		d, err := time.ParseDuration(c.Timeout)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("chat teams: timeout %q is not a positive duration", c.Timeout)
		}
		timeout = d
	}
	// Bot Connector calls carry the bot's token: never follow a redirect.
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	p := &Provider{appID: c.AppID, tenantID: strings.ToLower(c.TenantID),
		service: strings.TrimRight(c.ServiceURL, "/") + "/", tokenURL: c.TokenURL, openID: c.OpenIDURL,
		password: host.Var(orDefault(c.AppPasswordEnv, DefaultAppPasswordEnv)),
		http:     client, now: time.Now}
	if err := p.password.Check(ctx); err != nil {
		return nil, fmt.Errorf("chat teams: %w", err)
	}
	return p, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// Info implements chat.Provider.
func (p *Provider) Info() chat.Info { return chat.Info{Name: Name} }

// Post implements chat.Provider: it starts a conversation (a new thread)
// in the channel with the card as its first activity.
func (p *Provider) Post(ctx context.Context, channel string, a chat.Approval) (chat.MessageRef, error) {
	body := map[string]any{"isGroup": true, "activity": cardActivity(a),
		"channelData": map[string]any{"channel": map[string]string{"id": channel}, "tenant": map[string]string{"id": p.tenantID}}}
	var out struct {
		ID         string `json:"id"`
		ActivityID string `json:"activityId"`
	}
	if err := p.call(ctx, http.MethodPost, p.service+"v3/conversations", body, &out); err != nil {
		return chat.MessageRef{}, err
	}
	if out.ID == "" || out.ActivityID == "" {
		return chat.MessageRef{}, errors.New("chat teams: create conversation: no conversation or activity id in the answer")
	}
	return chat.MessageRef{Channel: out.ID, ID: out.ActivityID}, nil
}

// Update implements chat.Provider.
func (p *Provider) Update(ctx context.Context, ref chat.MessageRef, a chat.Approval) error {
	return p.call(ctx, http.MethodPut, activityURL(p.service, ref.Channel, ref.ID), cardActivity(a), nil)
}

func activityURL(service, conversation, activity string) string {
	return strings.TrimRight(service, "/") + "/v3/conversations/" + url.PathEscape(conversation) + "/activities/" + url.PathEscape(activity)
}

// apiError is a Bot Connector answer outside 2xx.
type apiError struct {
	status int
	code   string
}

func (e *apiError) Error() string { return fmt.Sprintf("teams: HTTP %d %s", e.status, e.code) }

// call sends a JSON request to the Bot Connector with the bot's token.
func (p *Provider) call(ctx context.Context, method, target string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("chat teams: encode request: %w", err)
	}
	token, err := p.accessToken(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("chat teams: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("chat teams: %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("chat teams: read answer: %w", err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("chat teams: rate limited, retry after %ss", resp.Header.Get("Retry-After"))
	}
	if resp.StatusCode/100 != 2 {
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &env)
		e := &apiError{status: resp.StatusCode, code: env.Error.Code}
		if resp.StatusCode == http.StatusUnauthorized {
			p.dropToken(token) // a rotated secret gets a new token next time
		}
		// 404: no such conversation or activity; 403: the bot is not (or
		// no longer) in the team.
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("chat teams: %s: %w", method, errors.Join(chat.ErrNotFound, e))
		}
		return fmt.Errorf("chat teams: %s: %w", method, e)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("chat teams: decode answer: %w", err)
		}
	}
	return nil
}

// accessToken returns a Bot Connector token from the client credentials
// grant, cached until shortly before it expires.
func (p *Provider) accessToken(ctx context.Context) (string, error) {
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	if p.token != "" && p.now().Add(tokenMargin).Before(p.expires) {
		return p.token, nil
	}
	secret, err := p.password.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("chat teams: app password: %w", err)
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {p.appID},
		"client_secret": {secret}, "scope": {connectorScope}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("chat teams: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("chat teams: token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&out); err != nil {
		return "", fmt.Errorf("chat teams: token: HTTP %d: %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		return "", fmt.Errorf("chat teams: token: HTTP %d %s", resp.StatusCode, out.Error)
	}
	p.token, p.expires = out.AccessToken, p.now().Add(time.Duration(out.ExpiresIn)*time.Second)
	return p.token, nil
}

// dropToken forgets token if it is still the cached one.
func (p *Provider) dropToken(token string) {
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	if p.token == token {
		p.token = ""
	}
}
