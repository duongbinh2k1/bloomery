package runner

import (
	"net"
	"net/url"
	"strings"
)

// Special names in an egress allowlist (DESIGN §13.3).
const (
	EgressGateway  = "gateway"
	EgressGit      = "git"
	EgressRegistry = "registry"
)

// resolveEgress replaces special names with this runner's addresses. A
// special name without an address is dropped (fail closed) and reported.
func resolveEgress(allow []string, names map[string]string, repoURL, gatewayURL string) (out, dropped []string) {
	for _, e := range allow {
		name := strings.TrimSpace(e)
		switch name {
		case EgressGateway, EgressGit, EgressRegistry:
		default:
			out = append(out, name)
			continue
		}
		addr := names[name]
		if addr == "" && name == EgressGit {
			addr = repoHost(repoURL)
		}
		if addr == "" && name == EgressGateway {
			addr = repoHost(gatewayURL)
		}
		if addr == "" {
			dropped = append(dropped, name)
			continue
		}
		out = append(out, addr)
	}
	return out, dropped
}

// repoHost is host:port of a network repository URL; empty for local paths.
func repoHost(raw string) string {
	if strings.HasPrefix(raw, "git@") { // scp-like: git@host:group/repo.git
		host, _, ok := strings.Cut(strings.TrimPrefix(raw, "git@"), ":")
		if ok && host != "" {
			return net.JoinHostPort(host, "22")
		}
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		case "ssh":
			port = "22"
		default:
			return ""
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}
