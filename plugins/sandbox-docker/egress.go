package sandboxdocker

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	defaultEgressNetwork = "bloomery-egress"
	// ProxyAlias is the proxy's name on a sandbox's internal network.
	ProxyAlias = "egress"
	// ProxyPort is where the proxy listens.
	ProxyPort  = 3128
	proxyMount = "/bloomery-egress"
)

// proxyNet gives each sandbox its own internal network (no route out) with
// one sidecar container on it running `bloomery egress-proxy` with the
// sandbox's allowlist. The sidecar is also on the shared outbound network,
// so it alone can reach allowed hosts (DESIGN §13.3, ADR 0016).
type proxyNet struct {
	cfg Config
}

// Network implements networker.
func (n *proxyNet) Network(ctx context.Context, bin, id string, allow []string) (string, map[string]string, func(), error) {
	if err := n.outbound(ctx, bin); err != nil {
		return "", nil, nil, err
	}
	internal, proxy := "bloomery-sb-"+id, "bloomery-egress-"+id
	label := LabelSandbox + "=" + id
	release := func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = runCLI(bg, bin, nil, "rm", "-f", proxy)
		_, _ = runCLI(bg, bin, nil, "network", "rm", "-f", internal)
	}
	if _, err := runCLI(ctx, bin, nil, "network", "create", "--internal", "--label", label, internal); err != nil {
		return "", nil, nil, err
	}
	if _, err := runCLI(ctx, bin, nil, n.proxyArgs(proxy, label, allow)...); err != nil {
		release()
		return "", nil, nil, err
	}
	steps := [][]string{
		{"network", "connect", "--alias", ProxyAlias, internal, proxy},
		{"start", proxy},
	}
	for _, args := range steps {
		if _, err := runCLI(ctx, bin, nil, args...); err != nil {
			release()
			return "", nil, nil, err
		}
	}
	if err := n.ready(ctx, bin, proxy); err != nil {
		release()
		return "", nil, nil, err
	}
	url := fmt.Sprintf("http://%s:%d", ProxyAlias, ProxyPort)
	env := map[string]string{
		"HTTP_PROXY": url, "HTTPS_PROXY": url, "http_proxy": url, "https_proxy": url,
		"NO_PROXY": "localhost,127.0.0.1", "no_proxy": "localhost,127.0.0.1",
	}
	return internal, env, release, nil
}

// proxyArgs creates the sidecar, locked down like a sandbox. It joins the
// outbound network at creation (for upstream DNS) and the internal network
// before it starts.
func (n *proxyNet) proxyArgs(name, label string, allow []string) []string {
	return []string{"create", "--name", name, "--label", label, "--network", n.cfg.EgressNetwork,
		"--init", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", "65532:65532",
		"--pids-limit", "256", "--memory", "128m",
		"--mount", "type=bind,src=" + n.cfg.EgressProxyBinary + ",dst=" + proxyMount + ",readonly",
		"--entrypoint", proxyMount, n.cfg.EgressImage, "egress-proxy", "--listen", fmt.Sprintf(":%d", ProxyPort),
		"--allow", strings.Join(allow, ",")}
}

// outbound creates the shared outbound network if it does not exist.
func (n *proxyNet) outbound(ctx context.Context, bin string) error {
	if _, err := runCLI(ctx, bin, nil, "network", "inspect", n.cfg.EgressNetwork); err == nil {
		return nil
	}
	_, err := runCLI(ctx, bin, nil, "network", "create", "--label", LabelSandbox+"=shared", n.cfg.EgressNetwork)
	if err != nil && !strings.Contains(err.Error(), "exists") {
		return fmt.Errorf("docker sandbox: outbound network: %w", err)
	}
	return nil
}

// ready waits for the proxy's health endpoint.
func (n *proxyNet) ready(ctx context.Context, bin, proxy string) error {
	deadline := time.Now().Add(readyTimeout)
	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", ProxyPort)
	for {
		_, err := runCLI(ctx, bin, nil, "exec", proxy, "wget", "-q", "-O", "/dev/null", url)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			logs, _ := runCLI(context.WithoutCancel(ctx), bin, nil, "logs", "--tail", "20", proxy)
			return fmt.Errorf("docker sandbox: egress proxy did not start: %w; logs: %s", err, strings.TrimSpace(logs))
		}
		time.Sleep(100 * time.Millisecond)
	}
}
