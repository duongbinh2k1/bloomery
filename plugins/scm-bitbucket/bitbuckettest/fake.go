// Package bitbuckettest is an in-memory stand-in for the parts of
// Bitbucket Cloud's REST API 2.0 the bitbucket SCM provider uses, for tests
// without a network. It serves at the root of its URL what
// https://api.bitbucket.org/2.0 serves.
package bitbuckettest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Repo is one fake repository.
type Repo struct {
	Branches     map[string]string // name → full commit hash
	PullRequests []*PullRequest
	// Statuses are the build statuses on commits, one per commit and key:
	// a repeat with the same key overwrites, as Bitbucket does.
	Statuses []Status
}

// PullRequest is a fake pull request; its id is its position, from 1.
type PullRequest struct {
	ID          int
	Title       string
	Description string
	Source      string
	Destination string
	State       string // OPEN, MERGED, DECLINED
	Comments    []string
}

// Status is a build status as the API stores it.
type Status struct {
	Commit      string `json:"-"`
	Key         string `json:"key"`
	State       string `json:"state"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
	Refname     string `json:"refname,omitempty"`
}

// hasCommit reports whether hash is a branch head; the fake knows no other
// commits.
func (r *Repo) hasCommit(hash string) bool {
	for _, b := range r.Branches {
		if b == hash {
			return true
		}
	}
	return false
}

// Server is a fake Bitbucket Cloud API.
type Server struct {
	*httptest.Server
	token string
	mu    sync.Mutex
	repos map[string]*Repo // "workspace/slug" → repo
}

// New starts a fake that accepts the access token as a bearer token.
func New(token string) *Server {
	s := &Server{token: token, repos: map[string]*Repo{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// AddRepo creates a repository ("workspace/slug") with branches.
func (s *Server) AddRepo(path string, branches map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos[path] = &Repo{Branches: branches}
}

// SetStatus sets a build status as a CI tool would.
func (s *Server) SetStatus(path string, st Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos[path].setStatus(st)
}

func (r *Repo) setStatus(st Status) {
	for i, old := range r.Statuses {
		if old.Commit == st.Commit && old.Key == st.Key {
			r.Statuses[i] = st
			return
		}
	}
	r.Statuses = append(r.Statuses, st)
}

// Repo returns a copy of a repository's state.
func (s *Server) Repo(path string) Repo {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.repos[path]
	out := Repo{Branches: map[string]string{}, Statuses: slices.Clone(r.Statuses)}
	for k, v := range r.Branches {
		out.Branches[k] = v
	}
	for _, pr := range r.PullRequests {
		c := *pr
		c.Comments = slices.Clone(pr.Comments)
		out.PullRequests = append(out.PullRequests, &c)
	}
	return out
}

// route matches /repositories/{workspace}/{slug}/{rest}.
var route = regexp.MustCompile(`^/repositories/([^/]+)/([^/]+)(?:/(.*))?$`)

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		writeError(w, http.StatusUnauthorized, "Access token expired or invalid")
		return
	}
	m := route.FindStringSubmatch(r.URL.EscapedPath())
	if m == nil {
		writeError(w, http.StatusNotFound, "Resource not found")
		return
	}
	ws, _ := url.PathUnescape(m[1])
	slug, _ := url.PathUnescape(m[2])
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.repos[ws+"/"+slug]
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("Repository %s/%s not found", ws, slug))
		return
	}
	rest := m[3]
	parts := strings.Split(rest, "/")
	switch {
	case r.Method == http.MethodGet && rest == "":
		writeJSON(w, http.StatusOK, map[string]any{"type": "repository", "full_name": ws + "/" + slug})
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "refs/branches/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(rest, "refs/branches/"))
		hash, ok := repo.Branches[name]
		if !ok {
			writeError(w, http.StatusNotFound, "Branch not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "target": map[string]any{"hash": hash}})
	case r.Method == http.MethodGet && rest == "pullrequests":
		s.listPullRequests(w, r, repo)
	case r.Method == http.MethodPost && rest == "pullrequests":
		s.createPullRequest(w, r, repo)
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "pullrequests" && parts[2] == "comments":
		comment(w, r, repo, parts[1])
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "commit" && parts[2] == "statuses":
		hash, _ := url.PathUnescape(parts[1])
		values := []Status{}
		for _, st := range repo.Statuses {
			if st.Commit == hash {
				values = append(values, st)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"values": values, "pagelen": len(values)})
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "commit" && parts[2] == "statuses" && parts[3] == "build":
		hash, _ := url.PathUnescape(parts[1])
		createStatus(w, r, repo, hash)
	default:
		writeError(w, http.StatusNotFound, "Resource not found")
	}
}

// query matches the one filter the provider sends (Bitbucket's filtering
// language): source.branch.name = "a" AND destination.branch.name = "b".
var query = regexp.MustCompile(`^source\.branch\.name = "((?:[^"\\]|\\.)*)" AND destination\.branch\.name = "((?:[^"\\]|\\.)*)"$`)

func unquote(s string) string {
	return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(s)
}

func (s *Server) listPullRequests(w http.ResponseWriter, r *http.Request, repo *Repo) {
	q := r.URL.Query()
	state := q.Get("state")
	if state == "" {
		state = "OPEN"
	}
	var src, dst string
	if f := q.Get("q"); f != "" {
		m := query.FindStringSubmatch(f)
		if m == nil {
			writeError(w, http.StatusBadRequest, "Invalid query")
			return
		}
		src, dst = unquote(m[1]), unquote(m[2])
	}
	values := []map[string]any{}
	for _, pr := range repo.PullRequests {
		if pr.State == state && (src == "" || pr.Source == src) && (dst == "" || pr.Destination == dst) {
			values = append(values, s.pullJSON(pr, repo))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"values": values, "pagelen": len(values)})
}

// pullJSON shows commit hashes shortened to 12 characters, as Bitbucket's
// pull request resources do.
func (s *Server) pullJSON(pr *PullRequest, repo *Repo) map[string]any {
	short := repo.Branches[pr.Source]
	if len(short) > 12 {
		short = short[:12]
	}
	return map[string]any{"id": pr.ID, "title": pr.Title, "description": pr.Description, "state": pr.State,
		"source":      map[string]any{"branch": map[string]any{"name": pr.Source}, "commit": map[string]any{"hash": short}},
		"destination": map[string]any{"branch": map[string]any{"name": pr.Destination}},
		"links":       map[string]any{"html": map[string]any{"href": fmt.Sprintf("%s/pull-requests/%d", s.URL, pr.ID)}}}
}

func (s *Server) createPullRequest(w http.ResponseWriter, r *http.Request, repo *Repo) {
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Source      struct {
			Branch struct {
				Name string `json:"name"`
			} `json:"branch"`
		} `json:"source"`
		Destination struct {
			Branch struct {
				Name string `json:"name"`
			} `json:"branch"`
		} `json:"destination"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Title == "" || in.Source.Branch.Name == "" {
		writeError(w, http.StatusBadRequest, "title and source are required")
		return
	}
	dst := in.Destination.Branch.Name
	if dst == "" {
		dst = "main"
	}
	if _, ok := repo.Branches[in.Source.Branch.Name]; !ok {
		writeError(w, http.StatusBadRequest, "source: branch not found")
		return
	}
	pr := &PullRequest{ID: len(repo.PullRequests) + 1, Title: in.Title, Description: in.Description,
		Source: in.Source.Branch.Name, Destination: dst, State: "OPEN"}
	repo.PullRequests = append(repo.PullRequests, pr)
	writeJSON(w, http.StatusCreated, s.pullJSON(pr, repo))
}

func comment(w http.ResponseWriter, r *http.Request, repo *Repo, id string) {
	n, err := strconv.Atoi(id)
	if err != nil || n < 1 || n > len(repo.PullRequests) {
		writeError(w, http.StatusNotFound, "Pull request not found")
		return
	}
	var in struct {
		Content struct {
			Raw string `json:"raw"`
		} `json:"content"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Content.Raw == "" {
		writeError(w, http.StatusBadRequest, "content.raw is required")
		return
	}
	pr := repo.PullRequests[n-1]
	pr.Comments = append(pr.Comments, in.Content.Raw)
	writeJSON(w, http.StatusCreated, map[string]any{"id": len(pr.Comments), "content": map[string]any{"raw": in.Content.Raw}})
}

// states are the build status states Bitbucket accepts.
var states = []string{"FAILED", "INPROGRESS", "STOPPED", "SUCCESSFUL"}

func createStatus(w http.ResponseWriter, r *http.Request, repo *Repo, hash string) {
	var in Status
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Key == "" || !slices.Contains(states, in.State) {
		writeError(w, http.StatusBadRequest, "key and a valid state are required")
		return
	}
	if !repo.hasCommit(hash) {
		writeError(w, http.StatusNotFound, "Commit not found")
		return
	}
	in.Commit = hash
	repo.setStatus(in)
	writeJSON(w, http.StatusCreated, in)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"type": "error", "error": map[string]any{"message": message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
