// Package eventswebhook is the builtin `webhook` event sink (DESIGN §21): it
// POSTs each event as structured CloudEvents JSON and signs it with
// pkg/webhooksig:
//
//	Bloomery-Signature: t=<unix>,v1=<hex(HMAC-SHA256(secret, t + "." + body))>
//
// Receivers check it with webhooksig.Verify. The secret is named in the
// config and read through the host, never from the config file.
//
// It may only import pkg/.
package eventswebhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
)

// Name is the sink's registered name.
const Name = "webhook"

// Header names.
const (
	HeaderSignature = webhooksig.Header
	HeaderDelivery  = "Bloomery-Delivery"
	HeaderEvent     = "Bloomery-Event"
)

const defaultTimeout = 10 * time.Second

func init() {
	events.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (events.Sink, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the sink.
type Config struct {
	URL string `json:"url"`
	// SecretEnv names the signing secret, read through the host at each
	// delivery (ADR 0038).
	SecretEnv string `json:"secretEnv"`
	// Timeout bounds one attempt; default 10s.
	Timeout string `json:"timeout,omitempty"`
}

// Sink posts to one URL.
type Sink struct {
	url    string
	secret plugin.SecretVar
	http   *http.Client
	now    func() time.Time
}

// New checks c and that the secret is set.
func New(ctx context.Context, c Config, host plugin.Host) (*Sink, error) {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("webhook: url %q must be an http(s) URL", c.URL)
	}
	if c.SecretEnv == "" {
		return nil, errors.New("webhook: secretEnv is required: every delivery is signed")
	}
	secret := host.Var(c.SecretEnv)
	if err := secret.Check(ctx); err != nil {
		return nil, fmt.Errorf("webhook: signing secret: %w", err)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("webhook: timeout %q is not a positive duration", c.Timeout)
		}
	}
	return &Sink{url: c.URL, secret: secret, now: time.Now,
		http: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Info implements events.Sink.
func (s *Sink) Info() events.Info { return events.Info{Name: Name} }

// Deliver implements events.Sink. 2xx is success; 408, 429 and 5xx are
// retried; other statuses are permanent failures.
func (s *Sink) Deliver(ctx context.Context, deliveryID string, e events.Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("webhook: encode event: %w: %w", err, events.ErrPermanent)
	}
	secret, err := s.secret.Get(ctx)
	if err != nil {
		return fmt.Errorf("webhook: signing secret: %w", err) // retried: the store may recover
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("webhook: %w: %w", err, events.ErrPermanent)
	}
	req.Header.Set("Content-Type", "application/cloudevents+json")
	req.Header.Set(HeaderSignature, webhooksig.Sign([]byte(secret), s.now(), body))
	req.Header.Set(HeaderDelivery, deliveryID)
	req.Header.Set(HeaderEvent, e.Type)
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch c := resp.StatusCode; {
	case c >= 200 && c < 300:
		return nil
	case c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500:
		return fmt.Errorf("webhook: HTTP %d", c)
	default:
		return fmt.Errorf("webhook: HTTP %d: %w", c, events.ErrPermanent)
	}
}
