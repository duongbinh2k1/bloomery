// Package gitlabtest is an in-memory stand-in for the parts of GitLab's
// REST API v4 the gitlab SCM provider uses, for tests without a network.
package gitlabtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Project is one fake project.
type Project struct {
	Branches      map[string]string // name → commit sha
	MergeRequests []*MergeRequest
	Tokens        []AccessToken
	Issues        []*Issue
	// Statuses are the external jobs set on commits, oldest first.
	Statuses []CommitStatus
}

// CommitStatus is an external job set through the commit status API.
type CommitStatus struct {
	SHA         string `json:"sha"`
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Description string `json:"description"`
	TargetURL   string `json:"target_url"`
}

// hasCommit reports whether sha is a branch head or a merge request head;
// the fake knows no other commits.
func (p *Project) hasCommit(sha string) bool {
	for _, b := range p.Branches {
		if b == sha {
			return true
		}
	}
	return slices.ContainsFunc(p.MergeRequests, func(mr *MergeRequest) bool { return mr.SHA == sha })
}

// Issue is a fake issue; its iid is its position, from 1.
type Issue struct {
	Title string
	Notes []string
}

// MergeRequest is a fake merge request.
type MergeRequest struct {
	IID          int      `json:"iid"`
	SourceBranch string   `json:"source_branch"`
	TargetBranch string   `json:"target_branch"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	SHA          string   `json:"sha"`
	WebURL       string   `json:"web_url"`
	State        string   `json:"state"`
	Notes        []string `json:"-"`
}

// AccessToken is an issued project access token. A token not revoked
// authenticates API calls like the server's token.
type AccessToken struct {
	ID          int      `json:"id"`
	Name        string   `json:"name"`
	Scopes      []string `json:"scopes"`
	AccessLevel int      `json:"access_level"`
	ExpiresAt   string   `json:"expires_at"`
	Token       string   `json:"token"`
	Revoked     bool     `json:"revoked"`
}

// Server is a fake GitLab.
type Server struct {
	*httptest.Server
	token    string
	mu       sync.Mutex
	projects map[string]*Project
	users    map[int64]string // id → username
	seq      int
	// FailRevokes makes the next revocations answer 500.
	FailRevokes int
}

// New starts a fake GitLab that accepts PRIVATE-TOKEN token.
func New(token string) *Server {
	s := &Server{token: token, projects: map[string]*Project{}, users: map[int64]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// AddProject creates a project ("group/name") with branches.
func (s *Server) AddProject(path string, branches map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projects[path] = &Project{Branches: branches}
}

// AddIssue creates an issue and returns its iid.
func (s *Server) AddIssue(path, title string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[path]
	p.Issues = append(p.Issues, &Issue{Title: title})
	return len(p.Issues)
}

// AddUser makes a user known to GET /users/:id.
func (s *Server) AddUser(id int64, username string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[id] = username
}

// SetBranch moves or creates a branch.
func (s *Server) SetBranch(path, branch, sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projects[path].Branches[branch] = sha
}

// Project returns a copy of a project's state.
func (s *Server) Project(path string) Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[path]
	out := Project{Branches: map[string]string{}, Tokens: append([]AccessToken(nil), p.Tokens...),
		Statuses: slices.Clone(p.Statuses)}
	for k, v := range p.Branches {
		out.Branches[k] = v
	}
	for _, is := range p.Issues {
		out.Issues = append(out.Issues, &Issue{Title: is.Title, Notes: append([]string(nil), is.Notes...)})
	}
	for _, mr := range p.MergeRequests {
		c := *mr
		c.Notes = append([]string(nil), mr.Notes...)
		out.MergeRequests = append(out.MergeRequests, &c)
	}
	return out
}

// authenticated reports whether token is the server's token or a project
// access token that was not revoked.
func (s *Server) authenticated(token string) bool {
	if token == s.token {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.projects {
		if slices.ContainsFunc(p.Tokens, func(t AccessToken) bool { return t.Token == token && !t.Revoked }) {
			return true
		}
	}
	return false
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if !s.authenticated(r.Header.Get("PRIVATE-TOKEN")) {
		http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	if id, ok := strings.CutPrefix(r.URL.EscapedPath(), "/api/v4/users/"); ok && r.Method == http.MethodGet {
		s.serveUser(w, id)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), "/api/v4/projects/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	id, tail, _ := strings.Cut(rest, "/")
	path, err := url.PathUnescape(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.projects[path]
	if !ok {
		http.Error(w, `{"message":"404 Project Not Found"}`, http.StatusNotFound)
		return
	}
	parts := strings.Split(tail, "/")
	switch {
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "repository" && parts[1] == "branches":
		name, _ := url.PathUnescape(parts[2])
		sha, ok := p.Branches[name]
		if !ok {
			http.Error(w, `{"message":"404 Branch Not Found"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "commit": map[string]any{"id": sha}})
	case r.Method == http.MethodGet && tail == "merge_requests":
		q := r.URL.Query()
		out := []*MergeRequest{}
		for _, mr := range p.MergeRequests {
			if (q.Get("state") == "" || q.Get("state") == mr.State) && (q.Get("source_branch") == "" || q.Get("source_branch") == mr.SourceBranch) &&
				(q.Get("target_branch") == "" || q.Get("target_branch") == mr.TargetBranch) {
				out = append(out, mr)
			}
		}
		writeJSON(w, http.StatusOK, out)
	case r.Method == http.MethodPost && tail == "merge_requests":
		var in MergeRequest
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.SourceBranch == "" || in.TargetBranch == "" || in.Title == "" {
			http.Error(w, `{"message":"bad request"}`, http.StatusBadRequest)
			return
		}
		sha, ok := p.Branches[in.SourceBranch]
		if !ok {
			http.Error(w, `{"message":"source branch does not exist"}`, http.StatusUnprocessableEntity)
			return
		}
		in.IID, in.SHA, in.State = len(p.MergeRequests)+1, sha, "opened"
		in.WebURL = fmt.Sprintf("%s/%s/-/merge_requests/%d", s.URL, path, in.IID)
		mr := in
		p.MergeRequests = append(p.MergeRequests, &mr)
		writeJSON(w, http.StatusCreated, mr)
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "merge_requests" && parts[2] == "notes":
		iid, _ := strconv.Atoi(parts[1])
		if iid < 1 || iid > len(p.MergeRequests) {
			http.Error(w, `{"message":"404 Not found"}`, http.StatusNotFound)
			return
		}
		var in struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		mr := p.MergeRequests[iid-1]
		mr.Notes = append(mr.Notes, in.Body)
		writeJSON(w, http.StatusCreated, map[string]any{"id": len(mr.Notes), "body": in.Body})
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "issues" && parts[2] == "notes":
		iid, _ := strconv.Atoi(parts[1])
		if iid < 1 || iid > len(p.Issues) {
			http.Error(w, `{"message":"404 Not found"}`, http.StatusNotFound)
			return
		}
		var in struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		is := p.Issues[iid-1]
		is.Notes = append(is.Notes, in.Body)
		writeJSON(w, http.StatusCreated, map[string]any{"id": len(is.Notes), "body": in.Body})
	case r.Method == http.MethodPost && len(parts) == 2 && parts[0] == "statuses":
		var in CommitStatus
		if json.NewDecoder(r.Body).Decode(&in) != nil ||
			!slices.Contains([]string{"pending", "running", "success", "failed", "canceled", "skipped"}, in.State) ||
			len(in.Description) > 255 || len(in.TargetURL) > 255 || len(in.Ref) > 255 {
			http.Error(w, `{"message":"400 Bad request"}`, http.StatusBadRequest)
			return
		}
		in.SHA, _ = url.PathUnescape(parts[1])
		if !p.hasCommit(in.SHA) {
			http.Error(w, `{"message":"404 References for commit Not Found"}`, http.StatusNotFound)
			return
		}
		if in.Name == "" {
			in.Name = "default"
		}
		p.Statuses = append(p.Statuses, in)
		writeJSON(w, http.StatusCreated, map[string]any{"id": len(p.Statuses), "sha": in.SHA, "name": in.Name, "status": in.State})
	case r.Method == http.MethodPost && tail == "access_tokens":
		var in AccessToken
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, `{"message":"bad request"}`, http.StatusBadRequest)
			return
		}
		if _, err := time.Parse(time.DateOnly, in.ExpiresAt); err != nil {
			http.Error(w, `{"message":"expires_at is invalid"}`, http.StatusBadRequest)
			return
		}
		s.seq++
		in.ID, in.Token, in.Revoked = s.seq, fmt.Sprintf("glpat-fake-%d", s.seq), false
		p.Tokens = append(p.Tokens, in)
		writeJSON(w, http.StatusCreated, in)
	case r.Method == http.MethodDelete && len(parts) == 2 && parts[0] == "access_tokens":
		if s.FailRevokes > 0 {
			s.FailRevokes--
			http.Error(w, `{"message":"500 Internal Server Error"}`, http.StatusInternalServerError)
			return
		}
		id, _ := strconv.Atoi(parts[1])
		i := slices.IndexFunc(p.Tokens, func(t AccessToken) bool { return t.ID == id && !t.Revoked })
		if i < 0 { // GitLab answers 404 for a token already revoked too
			http.Error(w, `{"message":"404 Not Found"}`, http.StatusNotFound)
			return
		}
		p.Tokens[i].Revoked = true
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveUser(w http.ResponseWriter, id string) {
	n, _ := strconv.ParseInt(id, 10, 64)
	s.mu.Lock()
	name, ok := s.users[n]
	s.mu.Unlock()
	if !ok {
		http.Error(w, `{"message":"404 User Not Found"}`, http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": n, "username": name})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
