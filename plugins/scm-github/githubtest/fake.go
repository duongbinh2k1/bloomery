// Package githubtest is an in-memory stand-in for the parts of GitHub's
// REST API the github SCM provider uses, for tests without a network.
//
// It accepts a static token with full access, and, once an App is enabled,
// App JWTs (checked against the App's public key) for installation lookup
// and token minting. Installation tokens are limited to the repositories
// and permissions they were minted with, so tests can check what each
// token may do.
package githubtest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Repo is one fake repository.
type Repo struct {
	Branches     map[string]string // name → commit sha
	Pulls        []*Pull
	Issues       []*Issue
	WorkflowRuns []WorkflowRun
	// CheckRuns are those Apps wrote, oldest first.
	CheckRuns []CheckRun
	// Statuses are the commit statuses written, oldest first: GitHub
	// keeps them all and shows the latest of each context.
	Statuses []Status
}

// CheckRun is a check run an App wrote.
type CheckRun struct {
	ID         int64
	AppID      int64
	Name       string
	HeadSHA    string
	ExternalID string
	Conclusion string
	DetailsURL string
	Title      string
	Summary    string
	// Updates counts the PATCHes after creation.
	Updates int
}

// Status is a commit status.
type Status struct {
	SHA         string
	State       string
	TargetURL   string
	Description string
	Context     string
}

// WorkflowRun is a GitHub Actions workflow run on a commit.
type WorkflowRun struct {
	ID         int64
	Name       string
	HeadSHA    string
	HeadBranch string
	Status     string // queued, in_progress, completed
	Conclusion string // success, failure, ... once completed
}

// Issue is a fake issue. Issues and pull requests share one numbering, as
// on GitHub.
type Issue struct {
	Number   int
	Title    string
	Comments []string
}

func (r *Repo) next() int { return len(r.Pulls) + len(r.Issues) + 1 }

// Pull is a fake pull request.
type Pull struct {
	Number   int
	Head     string
	Base     string
	Title    string
	Body     string
	SHA      string
	HTMLURL  string
	State    string
	Comments []string
}

// Grant is an installation token the fake minted.
type Grant struct {
	Token        string
	Repositories []string // "owner/name"
	Permissions  map[string]string
	ExpiresAt    time.Time
	// Revoked is set by DELETE /installation/token; the token no longer
	// works.
	Revoked bool
}

type app struct {
	id            int64
	key           *rsa.PublicKey
	installations map[string]int64 // "owner/name" → installation id
}

// Server is a fake GitHub API.
type Server struct {
	*httptest.Server
	mu     sync.Mutex
	static string
	repos  map[string]*Repo
	grants map[string]*Grant
	app    *app
	seq    int
	now    func() time.Time
	// FailRevokes makes the next token revocations answer 500.
	FailRevokes int
}

// New starts a fake GitHub that accepts the bearer token static ("" for
// none: App tokens only).
func New(static string) *Server {
	s := &Server{static: static, repos: map[string]*Repo{}, grants: map[string]*Grant{}, now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{owner}/{repo}/branches/{branch...}", s.branch)
	mux.HandleFunc("GET /repos/{owner}/{repo}/pulls", s.listPulls)
	mux.HandleFunc("POST /repos/{owner}/{repo}/pulls", s.createPull)
	mux.HandleFunc("POST /repos/{owner}/{repo}/issues/{number}/comments", s.comment)
	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/runs", s.listWorkflowRuns)
	mux.HandleFunc("GET /repos/{owner}/{repo}/commits/{sha}/check-runs", s.listCheckRuns)
	mux.HandleFunc("POST /repos/{owner}/{repo}/check-runs", s.createCheckRun)
	mux.HandleFunc("PATCH /repos/{owner}/{repo}/check-runs/{id}", s.updateCheckRun)
	mux.HandleFunc("POST /repos/{owner}/{repo}/statuses/{sha}", s.createStatus)
	mux.HandleFunc("GET /repos/{owner}/{repo}/installation", s.installation)
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", s.accessToken)
	mux.HandleFunc("DELETE /installation/token", s.revokeToken)
	s.Server = httptest.NewServer(mux)
	return s
}

// AppKey generates an App private key, PEM encoded (PKCS#1, as GitHub
// hands it out), and its public key for EnableApp.
func AppKey() (string, *rsa.PublicKey) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})), &k.PublicKey
}

// EnableApp lets the App with this id and public key sign JWTs.
func (s *Server) EnableApp(id int64, key *rsa.PublicKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.app = &app{id: id, key: key, installations: map[string]int64{}}
}

// Install installs the App on a repository ("owner/name").
func (s *Server) Install(repo string, installation int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.app.installations[repo] = installation
}

// AddIssue creates an issue and returns its number.
func (s *Server) AddIssue(path, title string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.repos[path]
	n := r.next()
	r.Issues = append(r.Issues, &Issue{Number: n, Title: title})
	return n
}

// SetWorkflowRun adds a workflow run to a repository ("owner/name"), or
// replaces the one with the same id.
func (s *Server) SetWorkflowRun(path string, run WorkflowRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.repos[path]
	for i, w := range r.WorkflowRuns {
		if w.ID == run.ID {
			r.WorkflowRuns[i] = run
			return
		}
	}
	r.WorkflowRuns = append(r.WorkflowRuns, run)
}

// SetClock replaces the fake's clock (token expiry, JWT checks).
func (s *Server) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// AddRepo creates a repository ("owner/name") with branches.
func (s *Server) AddRepo(path string, branches map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos[path] = &Repo{Branches: branches}
}

// Repo returns a copy of a repository's state.
func (s *Server) Repo(path string) Repo {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.repos[path]
	out := Repo{Branches: map[string]string{}}
	for k, v := range r.Branches {
		out.Branches[k] = v
	}
	for _, p := range r.Pulls {
		c := *p
		c.Comments = slices.Clone(p.Comments)
		out.Pulls = append(out.Pulls, &c)
	}
	for _, is := range r.Issues {
		c := *is
		c.Comments = slices.Clone(is.Comments)
		out.Issues = append(out.Issues, &c)
	}
	out.WorkflowRuns = slices.Clone(r.WorkflowRuns)
	out.CheckRuns = slices.Clone(r.CheckRuns)
	out.Statuses = slices.Clone(r.Statuses)
	return out
}

// Grants returns the installation tokens minted so far, oldest first.
func (s *Server) Grants() []Grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Grant, 0, len(s.grants))
	for _, g := range s.grants {
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b Grant) int { return strings.Compare(a.Token, b.Token) })
	return out
}

// Permissions a request needs.
const (
	needContentsRead = "contents:read"
	needPullsWrite   = "pull_requests:write"
	needIssuesWrite  = "issues:write"
	needActionsRead  = "actions:read"
	needChecksWrite  = "checks:write"
	needStatusWrite  = "statuses:write"
)

// authorize checks the bearer token may do need on repo and returns the
// repository, writing the error response when it may not. The caller
// holds s.mu.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request, need string) (*Repo, bool) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	path := r.PathValue("owner") + "/" + r.PathValue("repo")
	if token == "" || (token != s.static && s.grants[token] == nil) {
		writeError(w, http.StatusUnauthorized, "Bad credentials")
		return nil, false
	}
	if g := s.grants[token]; g != nil {
		if g.Revoked || s.now().After(g.ExpiresAt) {
			writeError(w, http.StatusUnauthorized, "Bad credentials")
			return nil, false
		}
		if !slices.Contains(g.Repositories, path) {
			writeError(w, http.StatusNotFound, "Not Found") // GitHub hides repositories a token cannot see
			return nil, false
		}
		if !allows(g.Permissions, need) {
			writeError(w, http.StatusForbidden, "Resource not accessible by integration")
			return nil, false
		}
	}
	repo, ok := s.repos[path]
	if !ok {
		writeError(w, http.StatusNotFound, "Not Found")
	}
	return repo, ok
}

func allows(perms map[string]string, need string) bool {
	name, level, _ := strings.Cut(need, ":")
	got := perms[name]
	return got == "write" || (got == "read" && level == "read")
}

func (s *Server) branch(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.authorize(w, r, needContentsRead)
	if !ok {
		return
	}
	name := r.PathValue("branch")
	sha, ok := repo.Branches[name]
	if !ok {
		writeError(w, http.StatusNotFound, "Branch not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "commit": map[string]any{"sha": sha}})
}

type pullJSON struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
	Head    struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func toJSON(p *Pull) pullJSON {
	out := pullJSON{Number: p.Number, Title: p.Title, Body: p.Body, State: p.State, HTMLURL: p.HTMLURL}
	out.Head.Ref, out.Head.SHA, out.Base.Ref = p.Head, p.SHA, p.Base
	return out
}

func (s *Server) listPulls(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.authorize(w, r, needPullsWrite)
	if !ok {
		return
	}
	q := r.URL.Query()
	_, head, _ := strings.Cut(q.Get("head"), ":") // "owner:branch"
	out := []pullJSON{}
	for _, p := range repo.Pulls {
		if (q.Get("state") == "" || q.Get("state") == "all" || q.Get("state") == p.State) &&
			(head == "" || head == p.Head) && (q.Get("base") == "" || q.Get("base") == p.Base) {
			out = append(out, toJSON(p))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// listWorkflowRuns filters by head_sha, as GitHub does.
func (s *Server) listWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.authorize(w, r, needActionsRead)
	if !ok {
		return
	}
	sha := r.URL.Query().Get("head_sha")
	runs := []map[string]any{}
	for _, run := range repo.WorkflowRuns {
		if sha == "" || run.HeadSHA == sha {
			var conclusion any
			if run.Conclusion != "" {
				conclusion = run.Conclusion
			}
			runs = append(runs, map[string]any{"id": run.ID, "name": run.Name, "head_sha": run.HeadSHA,
				"head_branch": run.HeadBranch, "status": run.Status, "conclusion": conclusion,
				"html_url": fmt.Sprintf("%s/%s/actions/runs/%d", s.URL, r.PathValue("owner")+"/"+r.PathValue("repo"), run.ID)})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total_count": len(runs), "workflow_runs": runs})
}

func (s *Server) createPull(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.authorize(w, r, needPullsWrite)
	if !ok {
		return
	}
	var in struct {
		Title, Head, Base, Body string
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Title == "" || in.Head == "" || in.Base == "" {
		writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	sha, ok := repo.Branches[in.Head]
	if _, base := repo.Branches[in.Base]; !ok || !base {
		writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	for _, p := range repo.Pulls {
		if p.State == "open" && p.Head == in.Head && p.Base == in.Base {
			writeError(w, http.StatusUnprocessableEntity, "A pull request already exists for "+in.Head)
			return
		}
	}
	n := repo.next()
	p := &Pull{Number: n, Head: in.Head, Base: in.Base, Title: in.Title, Body: in.Body, SHA: sha, State: "open",
		HTMLURL: fmt.Sprintf("%s/%s/%s/pull/%d", s.URL, r.PathValue("owner"), r.PathValue("repo"), n)}
	repo.Pulls = append(repo.Pulls, p)
	writeJSON(w, http.StatusCreated, toJSON(p))
}

// comment posts on a pull request (needs pull_requests:write) or an issue
// (needs issues:write).
func (s *Server) comment(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, _ := strconv.Atoi(r.PathValue("number"))
	var target *[]string
	need := needIssuesWrite
	if repo := s.repos[r.PathValue("owner")+"/"+r.PathValue("repo")]; repo != nil {
		for _, p := range repo.Pulls {
			if p.Number == n {
				target, need = &p.Comments, needPullsWrite
			}
		}
		for _, is := range repo.Issues {
			if is.Number == n {
				target = &is.Comments
			}
		}
	}
	if _, ok := s.authorize(w, r, need); !ok {
		return
	}
	if target == nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}
	var in struct{ Body string }
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Body == "" {
		writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	*target = append(*target, in.Body)
	writeJSON(w, http.StatusCreated, map[string]any{"id": len(*target), "body": in.Body})
}

// hasCommit reports whether sha is a branch head or a pull request head;
// the fake knows no other commits.
func (r *Repo) hasCommit(sha string) bool {
	for _, b := range r.Branches {
		if b == sha {
			return true
		}
	}
	return slices.ContainsFunc(r.Pulls, func(p *Pull) bool { return p.SHA == sha })
}

// checkRunAuth authorizes a check run call: only App installation tokens
// may write check runs. It returns the App's id.
func (s *Server) checkRunAuth(w http.ResponseWriter, r *http.Request) (*Repo, int64, bool) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	repo, ok := s.authorize(w, r, needChecksWrite)
	if !ok {
		return nil, 0, false
	}
	if s.grants[token] == nil {
		writeError(w, http.StatusForbidden, "You must authenticate via a GitHub App.")
		return nil, 0, false
	}
	return repo, s.app.id, true
}

type checkRunJSON struct {
	Name       string `json:"name"`
	HeadSHA    string `json:"head_sha"`
	ExternalID string `json:"external_id"`
	Conclusion string `json:"conclusion"`
	DetailsURL string `json:"details_url"`
	Output     struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	} `json:"output"`
}

var checkConclusions = []string{"action_required", "cancelled", "failure", "neutral", "success", "skipped", "timed_out"}

func (in checkRunJSON) valid() bool {
	return in.Name != "" && slices.Contains(checkConclusions, in.Conclusion) && in.Output.Title != "" && in.Output.Summary != "" &&
		len(in.Output.Summary) <= 65535
}

// listCheckRuns lists a commit's check runs, filtered by check_name and
// app_id; filter=latest (the default) keeps the newest per name and App.
func (s *Server) listCheckRuns(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.authorize(w, r, "checks:read")
	if !ok {
		return
	}
	q := r.URL.Query()
	seen := map[string]bool{}
	out := []map[string]any{}
	for i := len(repo.CheckRuns) - 1; i >= 0; i-- {
		c := repo.CheckRuns[i]
		key := fmt.Sprintf("%d/%s", c.AppID, c.Name)
		if c.HeadSHA != r.PathValue("sha") || (q.Get("check_name") != "" && q.Get("check_name") != c.Name) ||
			(q.Get("app_id") != "" && q.Get("app_id") != strconv.FormatInt(c.AppID, 10)) ||
			(q.Get("filter") != "all" && seen[key]) {
			continue
		}
		seen[key] = true
		out = append(out, map[string]any{"id": c.ID, "name": c.Name, "head_sha": c.HeadSHA, "external_id": c.ExternalID,
			"status": "completed", "conclusion": c.Conclusion, "app": map[string]any{"id": c.AppID}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"total_count": len(out), "check_runs": out})
}

func (s *Server) createCheckRun(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, appID, ok := s.checkRunAuth(w, r)
	if !ok {
		return
	}
	var in checkRunJSON
	if json.NewDecoder(r.Body).Decode(&in) != nil || !in.valid() || in.HeadSHA == "" {
		writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	if !repo.hasCommit(in.HeadSHA) {
		writeError(w, http.StatusUnprocessableEntity, "No commit found for SHA: "+in.HeadSHA)
		return
	}
	s.seq++
	c := CheckRun{ID: int64(s.seq), AppID: appID, Name: in.Name, HeadSHA: in.HeadSHA, ExternalID: in.ExternalID,
		Conclusion: in.Conclusion, DetailsURL: in.DetailsURL, Title: in.Output.Title, Summary: in.Output.Summary}
	repo.CheckRuns = append(repo.CheckRuns, c)
	writeJSON(w, http.StatusCreated, map[string]any{"id": c.ID, "name": c.Name, "head_sha": c.HeadSHA})
}

func (s *Server) updateCheckRun(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, appID, ok := s.checkRunAuth(w, r)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	i := slices.IndexFunc(repo.CheckRuns, func(c CheckRun) bool { return c.ID == id && c.AppID == appID })
	if i < 0 {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}
	var in checkRunJSON
	if json.NewDecoder(r.Body).Decode(&in) != nil || !in.valid() {
		writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	c := &repo.CheckRuns[i]
	c.Name, c.ExternalID, c.Conclusion, c.DetailsURL = in.Name, in.ExternalID, in.Conclusion, in.DetailsURL
	c.Title, c.Summary = in.Output.Title, in.Output.Summary
	c.Updates++
	writeJSON(w, http.StatusOK, map[string]any{"id": c.ID, "name": c.Name, "head_sha": c.HeadSHA})
}

func (s *Server) createStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.authorize(w, r, needStatusWrite)
	if !ok {
		return
	}
	var in struct {
		State       string `json:"state"`
		TargetURL   string `json:"target_url"`
		Description string `json:"description"`
		Context     string `json:"context"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || !slices.Contains([]string{"error", "failure", "pending", "success"}, in.State) {
		writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	sha := r.PathValue("sha")
	if !repo.hasCommit(sha) {
		writeError(w, http.StatusUnprocessableEntity, "No commit found for SHA: "+sha)
		return
	}
	if in.Context == "" {
		in.Context = "default"
	}
	repo.Statuses = append(repo.Statuses, Status{SHA: sha, State: in.State, TargetURL: in.TargetURL, Description: in.Description,
		Context: in.Context})
	writeJSON(w, http.StatusCreated, map[string]any{"state": in.State, "context": in.Context})
}

func (s *Server) installation(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.checkJWT(w, r) {
		return
	}
	id, ok := s.app.installations[r.PathValue("owner")+"/"+r.PathValue("repo")]
	if !ok {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "app_id": s.app.id})
}

func (s *Server) accessToken(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.checkJWT(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}
	var in struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	g := &Grant{Permissions: in.Permissions, ExpiresAt: s.now().Add(time.Hour).UTC().Truncate(time.Second)}
	for repo, inst := range s.app.installations {
		_, name, _ := strings.Cut(repo, "/")
		if inst == id && (len(in.Repositories) == 0 || slices.Contains(in.Repositories, name)) {
			g.Repositories = append(g.Repositories, repo)
		}
	}
	if len(g.Repositories) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "There is at least one repository that does not exist or is not accessible")
		return
	}
	s.seq++
	g.Token = fmt.Sprintf("ghs_fake%04d", s.seq)
	s.grants[g.Token] = g
	writeJSON(w, http.StatusCreated, map[string]any{"token": g.Token, "expires_at": g.ExpiresAt.Format(time.RFC3339),
		"permissions": g.Permissions})
}

// revokeToken revokes the installation token the request is authenticated
// with, as GitHub does: a token revoked or expired is refused with 401.
func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.FailRevokes > 0 {
		s.FailRevokes--
		writeError(w, http.StatusInternalServerError, "Server Error")
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	g := s.grants[token]
	if g == nil || g.Revoked || s.now().After(g.ExpiresAt) {
		writeError(w, http.StatusUnauthorized, "Bad credentials")
		return
	}
	g.Revoked = true
	w.WriteHeader(http.StatusNoContent)
}

// checkJWT verifies an App JWT (RS256, issued by the enabled App, at most
// ten minutes long, not expired). The caller holds s.mu.
func (s *Server) checkJWT(w http.ResponseWriter, r *http.Request) bool {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if s.app == nil {
		writeError(w, http.StatusUnauthorized, "no GitHub App is enabled")
		return false
	}
	if err := verifyJWT(token, s.app, s.now()); err != nil {
		writeError(w, http.StatusUnauthorized, "A JSON web token could not be decoded: "+err.Error())
		return false
	}
	return true
}

func verifyJWT(token string, a *app, now time.Time) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("not a JWT")
	}
	var header struct{ Alg string }
	if err := decodePart(parts[0], &header); err != nil || header.Alg != "RS256" {
		return errors.New("alg must be RS256")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return errors.New("bad signature encoding")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(a.key, crypto.SHA256, sum[:], sig) != nil {
		return errors.New("signature does not match the App's key")
	}
	var claims struct {
		Iat, Exp int64
		Iss      json.RawMessage
	}
	if err := decodePart(parts[1], &claims); err != nil {
		return errors.New("bad claims")
	}
	if strings.Trim(string(claims.Iss), `"`) != strconv.FormatInt(a.id, 10) {
		return errors.New("iss is not the App id")
	}
	if claims.Exp <= now.Unix() || claims.Exp-claims.Iat > 600 {
		return errors.New("expired or longer than ten minutes")
	}
	return nil
}

func decodePart(part string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"message": message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
