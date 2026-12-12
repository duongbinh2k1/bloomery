// Package slack is the builtin chat provider for Slack (ADR 0037): approval
// requests as Block Kit messages with Approve and Reject buttons, a modal
// for the rejection comment, and the /bloomery command for identity links.
package slack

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
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// Name is the provider's name in server configuration.
const Name = "slack"

// Defaults.
const (
	DefaultAPIURL           = "https://slack.com/api"
	DefaultBotTokenEnv      = "SLACK_BOT_TOKEN"
	DefaultSigningSecretEnv = "SLACK_SIGNING_SECRET"
	defaultTimeout          = 10 * time.Second
	maxBody                 = 1 << 20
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

// Config configures the provider. The two secrets are named, and read
// through the host each time they are used (ADR 0038).
type Config struct {
	// APIURL is the Web API base (default https://slack.com/api).
	APIURL string `json:"apiURL,omitempty"`
	// BotTokenEnv names the variable holding the bot token (xoxb-…,
	// scopes chat:write and commands). Default SLACK_BOT_TOKEN.
	BotTokenEnv string `json:"botTokenEnv,omitempty"`
	// SigningSecretEnv names the variable holding the app's signing
	// secret. Default SLACK_SIGNING_SECRET.
	SigningSecretEnv string `json:"signingSecretEnv,omitempty"`
	Timeout          string `json:"timeout,omitempty"`
}

// Provider implements chat.Provider for one Slack app.
type Provider struct {
	api    string
	token  plugin.SecretVar
	secret plugin.SecretVar
	http   *http.Client
	now    func() time.Time
}

// New checks c and that both secrets are set.
func New(ctx context.Context, c Config, host plugin.Host) (*Provider, error) {
	api := strings.TrimRight(orDefault(c.APIURL, DefaultAPIURL), "/")
	if u, err := url.Parse(api); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("chat slack: apiURL %q must be an http(s) URL", c.APIURL)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		d, err := time.ParseDuration(c.Timeout)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("chat slack: timeout %q is not a positive duration", c.Timeout)
		}
		timeout = d
	}
	p := &Provider{api: api, http: &http.Client{Timeout: timeout}, now: time.Now,
		token:  host.Var(orDefault(c.BotTokenEnv, DefaultBotTokenEnv)),
		secret: host.Var(orDefault(c.SigningSecretEnv, DefaultSigningSecretEnv))}
	for _, v := range []plugin.SecretVar{p.token, p.secret} {
		if err := v.Check(ctx); err != nil {
			return nil, fmt.Errorf("chat slack: %w", err)
		}
	}
	return p, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Info implements chat.Provider.
func (p *Provider) Info() chat.Info { return chat.Info{Name: Name} }

// Post implements chat.Provider.
func (p *Provider) Post(ctx context.Context, channel string, a chat.Approval) (chat.MessageRef, error) {
	blocks, err := approvalBlocks(a)
	if err != nil {
		return chat.MessageRef{}, err
	}
	var out struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
	}
	if err := p.call(ctx, "chat.postMessage", map[string]any{"channel": channel, "text": fallback(a), "blocks": blocks,
		"unfurl_links": false, "unfurl_media": false}, &out); err != nil {
		return chat.MessageRef{}, err
	}
	return chat.MessageRef{Channel: out.Channel, ID: out.TS}, nil
}

// Update implements chat.Provider.
func (p *Provider) Update(ctx context.Context, ref chat.MessageRef, a chat.Approval) error {
	blocks, err := approvalBlocks(a)
	if err != nil {
		return err
	}
	return p.call(ctx, "chat.update", map[string]any{"channel": ref.Channel, "ts": ref.ID, "text": fallback(a), "blocks": blocks}, nil)
}

// apiError is a Web API answer with ok: false.
type apiError struct{ code string }

func (e *apiError) Error() string { return "slack: " + e.code }

// notFound lists Web API errors meaning the channel or message is gone.
var notFound = map[string]bool{"channel_not_found": true, "message_not_found": true, "not_in_channel": true, "is_archived": true}

// call posts a JSON request to a Web API method.
func (p *Provider) call(ctx context.Context, method string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("chat slack: encode %s: %w", method, err)
	}
	token, err := p.token.Get(ctx)
	if err != nil {
		return fmt.Errorf("chat slack: %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.api+"/"+method, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("chat slack: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("chat slack: %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("chat slack: read %s: %w", method, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("chat slack: %s: rate limited, retry after %ss", method, resp.Header.Get("Retry-After"))
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("chat slack: %s: HTTP %d", method, resp.StatusCode)
	}
	var env struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("chat slack: decode %s: %w", method, err)
	}
	if !env.OK {
		if notFound[env.Error] {
			return fmt.Errorf("chat slack: %s: %w", method, errors.Join(chat.ErrNotFound, &apiError{code: env.Error}))
		}
		return fmt.Errorf("chat slack: %s: %w", method, &apiError{code: env.Error})
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("chat slack: decode %s: %w", method, err)
		}
	}
	return nil
}
