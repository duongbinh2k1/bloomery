package resource

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"strings"
)

var (
	gitCommitRe = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
	// ociRefRe: registry host[:port], a repository path, then a tag and/or
	// a sha256 digest.
	ociRefRe = regexp.MustCompile(`^([a-z0-9.-]+(:[0-9]+)?)/([a-z0-9]+([._-][a-z0-9]+)*)(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(@sha256:[a-f0-9]{64})?$`)
)

// Check reports what is wrong with s, if anything: exactly one of Git and
// OCI, a full commit id, a clean relative path, an explicit registry host.
func (s SkillSource) Check() error {
	switch {
	case s.Git != nil && s.OCI != "":
		return errors.New("source names both git and oci; pick one")
	case s.Git != nil:
		return s.Git.check()
	case s.OCI != "":
		if strings.Contains(s.OCI, "://") {
			return fmt.Errorf("source.oci %q is a reference without a scheme (registry/repo:tag or registry/repo@sha256:...)", s.OCI)
		}
		m := ociRefRe.FindStringSubmatch(s.OCI)
		if m == nil {
			return fmt.Errorf("source.oci %q is not registry/repo[:tag][@sha256:<hex>]", s.OCI)
		}
		if host := m[1]; !strings.ContainsAny(host, ".:") && host != "localhost" {
			return fmt.Errorf("source.oci %q must start with a registry host (registry.example.com/...)", s.OCI)
		}
		return nil
	}
	return errors.New("source names neither git nor oci")
}

func (g GitSource) check() error {
	u, err := url.Parse(g.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("source.git.url %q must be an http(s) URL with no credentials, query or fragment", g.URL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !IsLoopbackHost(u.Hostname()) {
			return fmt.Errorf("source.git.url %q: plain http is accepted only for loopback hosts", g.URL)
		}
	default:
		return fmt.Errorf("source.git.url %q must be https", g.URL)
	}
	if !gitCommitRe.MatchString(g.Commit) {
		return fmt.Errorf("source.git.commit %q must be a full commit id (40 or 64 hex digits); branches and tags move", g.Commit)
	}
	if p := g.Path; p != "" && (path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") ||
		strings.ContainsAny(p, "\\:\x00") || strings.HasPrefix(p, "-")) {
		return fmt.Errorf("source.git.path %q must be a clean relative path", p)
	}
	return nil
}

// Host is the host the source is fetched from, for the server's allowlist
// and credentials (lowercase, with a port if the source names one).
func (s SkillSource) Host() string {
	if s.Git != nil {
		if u, err := url.Parse(s.Git.URL); err == nil {
			return strings.ToLower(u.Host)
		}
		return ""
	}
	host, _, _ := strings.Cut(s.OCI, "/")
	return strings.ToLower(host)
}

// String is the canonical form recorded with the bundle, in the snapshot
// and in the task attestation: git+<url>@<commit>//<path> or oci://<ref>.
func (s SkillSource) String() string {
	if s.Git != nil {
		return "git+" + s.Git.URL + "@" + s.Git.Commit + "//" + s.Git.Path
	}
	if s.OCI != "" {
		return "oci://" + s.OCI
	}
	return ""
}

// IsLoopbackHost reports whether host (without a port) is localhost or a
// loopback address.
func IsLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
