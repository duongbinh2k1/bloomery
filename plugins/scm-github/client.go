package scmgithub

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
)

// apiVersion pins the REST API version (X-GitHub-Api-Version).
const apiVersion = "2022-11-28"

// repoPath is a repository's owner and name.
type repoPath struct {
	owner, name string
}

func (r repoPath) String() string { return r.owner + "/" + r.name }

// api is the escaped API path of the repository.
func (r repoPath) api() string {
	return "/repos/" + url.PathEscape(r.owner) + "/" + url.PathEscape(r.name)
}

// RepoPath extracts owner and name from a repository URL
// (https://github.com/owner/name(.git), git@github.com:owner/name.git,
// ssh://git@github.com/owner/name.git or owner/name).
func RepoPath(repoURL string) (owner, name string, err error) {
	path := repoURL
	switch {
	case strings.Contains(repoURL, "://"):
		u, err := url.Parse(repoURL)
		if err != nil {
			return "", "", fmt.Errorf("scm github: repository url %q: %w", repoURL, err)
		}
		path = u.Path
	case strings.Contains(repoURL, ":"):
		_, path, _ = strings.Cut(repoURL, ":")
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("scm github: repository url %q must name owner/repository", repoURL)
	}
	return parts[0], parts[1], nil
}

func parseRepo(repoURL string) (repoPath, error) {
	owner, name, err := RepoPath(repoURL)
	return repoPath{owner: owner, name: name}, err
}

// escapeRef escapes a branch name for a path, keeping its slashes.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// apiError is a non-2xx answer.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("scm github: HTTP %d: %s", e.status, e.message)
}

func isStatus(err error, status int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.status == status
}

// client sends REST calls to one GitHub API endpoint.
type client struct {
	base *url.URL
	http *http.Client
}

// call sends one request authenticated with bearer; path is escaped by the
// caller.
func (c *client) call(ctx context.Context, method, path string, query url.Values, bearer string, in, out any) error {
	u := *c.base
	u.RawPath = c.base.EscapedPath() + path
	u.Path, _ = url.PathUnescape(u.RawPath)
	u.RawQuery = query.Encode()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("scm github: encode request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return fmt.Errorf("scm github: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", "bloomery")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("scm github: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("scm github: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Message == "" {
			e.Message = strings.TrimSpace(string(raw))
		}
		return &apiError{status: resp.StatusCode, message: e.Message}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("scm github: decode %s %s: %w", method, path, err)
	}
	return nil
}
