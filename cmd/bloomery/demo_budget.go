package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
	eventswebhook "github.com/duongbinh2k1/bloomery/plugins/events-webhook"
)

// demoOptions vary `bloomery demo`.
type demoOptions struct {
	// NodeBudgetUSD caps design; 0 runs the plain demo. The mock agent
	// spends $0.015 per visit, so a cap below that blocks the rework.
	NodeBudgetUSD float64
}

// demoSecretEnv carries the demo webhook's secret to the server's sink:
// sinks read secrets from the environment only (DESIGN §21).
const demoSecretEnv = "BLOOMERY_DEMO_WEBHOOK_SECRET"

// demoWebhook is a local receiver for budget events. It verifies each
// signature and records the event types; nil when the budget scenario is off.
type demoWebhook struct {
	srv  *http.Server
	url  string
	out  io.Writer
	mu   sync.Mutex
	got  []string
	news chan struct{}
}

func startDemoWebhook(ctx context.Context, opts demoOptions, out io.Writer) (*demoWebhook, error) {
	if opts.NodeBudgetUSD <= 0 {
		return nil, nil
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, fmt.Errorf("webhook secret: %w", err)
	}
	secret := hex.EncodeToString(b[:])
	if err := os.Setenv(demoSecretEnv, secret); err != nil {
		return nil, fmt.Errorf("webhook secret: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("demo webhook: %w", err)
	}
	h := &demoWebhook{url: "http://" + ln.Addr().String() + "/events", out: out, news: make(chan struct{}, 1)}
	h.srv = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		if _, err := webhooksig.Verify([]byte(secret), r.Header.Get(webhooksig.Header), body, time.Now()); err != nil {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		typ := r.Header.Get(eventswebhook.HeaderEvent)
		h.mu.Lock()
		h.got = append(h.got, typ)
		h.mu.Unlock()
		_, _ = fmt.Fprintf(out, "    webhook    %s (signature ok)\n", typ)
		select {
		case h.news <- struct{}{}:
		default:
		}
	})}
	go func() { _ = h.srv.Serve(ln) }()
	return h, nil
}

func (h *demoWebhook) sinks() []server.EventSinkConfig {
	if h == nil {
		return nil
	}
	return []server.EventSinkConfig{{Name: "demo", Plugin: "webhook", Types: []string{"dev.bloomery.budget.*"},
		Config: map[string]any{"url": h.url, "secretEnv": demoSecretEnv}}}
}

func (h *demoWebhook) received() []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.got...)
}

func (h *demoWebhook) close() {
	if h != nil {
		_ = h.srv.Close()
	}
}

// waitFor blocks until the webhook has received typ.
func (h *demoWebhook) waitFor(ctx context.Context, typ string) error {
	for {
		for _, t := range h.received() {
			if t == typ {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s on the demo webhook: %w", typ, ctx.Err())
		case <-h.news:
		}
	}
}

// raiseDemoBudget waits for budget.exceeded on the webhook, then the
// project owner raises design's ceiling so the rework can run.
func raiseDemoBudget(ctx context.Context, owner clients, hook *demoWebhook, runID string, opts demoOptions, out io.Writer) error {
	if hook == nil {
		return errors.New("design is blocked but the budget scenario is off")
	}
	if err := hook.waitFor(ctx, "dev.bloomery.budget.exceeded"); err != nil {
		return err
	}
	usd := opts.NodeBudgetUSD + 1
	if _, err := owner.inbox.RaiseBudget(ctx, connect.NewRequest(&bloomeryv1.RaiseBudgetRequest{
		RunId: runID, NodeKey: "design", BudgetUsd: usd, Comment: "bloomery demo: allow the rework"})); err != nil {
		return rpcError("raise budget", err)
	}
	_, _ = fmt.Fprintf(out, "    %-10s ceiling raised to $%.2f by admin (project owner)\n", "design", usd)
	// Deliveries are asynchronous: wait for this one too, so the demo's
	// record of received events does not depend on timing.
	return hook.waitFor(ctx, "dev.bloomery.budget.raised")
}
