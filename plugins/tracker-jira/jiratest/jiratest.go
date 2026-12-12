// Package jiratest is an in-memory Jira REST API v2 for tests: issues,
// comments, remote links, /myself, and signed webhooks to send.
package jiratest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"

	jira "github.com/duongbinh2k1/bloomery/plugins/tracker-jira"
)

// Server is a fake Jira site. It accepts Basic auth with Email and Token
// (Cloud) or, when Email is empty, a Bearer Token (Data Center).
type Server struct {
	*httptest.Server
	Email, Token string
	// SelfID is the account the token belongs to.
	SelfID string

	mu       sync.Mutex
	issues   map[string]*Issue
	comments map[string][]Comment
	links    map[string][]Link
}

// Issue is a stored issue.
type Issue struct {
	Key, Project, Summary, Description, Reporter string
	Labels                                       []string
}

// Comment is a posted comment.
type Comment struct {
	Author, Body string
}

// Link is a remote link.
type Link struct {
	GlobalID, URL, Title, Summary string
	Resolved                      bool
}

// New starts a fake Jira accepting token for email ("" for Data Center).
func New(email, token string) *Server {
	s := &Server{Email: email, Token: token, SelfID: "bloomery-bot", issues: map[string]*Issue{},
		comments: map[string][]Comment{}, links: map[string][]Link{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// PutIssue stores an issue.
func (s *Server) PutIssue(i Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := i
	s.issues[i.Key] = &c
}

// Comments returns the comments posted on key.
func (s *Server) Comments(key string) []Comment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.comments[key])
}

// Links returns the remote links of key.
func (s *Server) Links(key string) []Link {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.links[key])
}

func (s *Server) authorized(r *http.Request) bool {
	if s.Email != "" {
		u, p, ok := r.BasicAuth()
		return ok && u == s.Email && p == s.Token
	}
	return r.Header.Get("Authorization") == "Bearer "+s.Token
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		fail(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/rest/api/2/")
	if path == "myself" && r.Method == http.MethodGet {
		reply(w, s.user(s.SelfID))
		return
	}
	rest, ok := strings.CutPrefix(path, "issue/")
	if !ok {
		fail(w, http.StatusNotFound, "no such resource")
		return
	}
	key, sub, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	is, ok := s.issues[key]
	if !ok {
		fail(w, http.StatusNotFound, "Issue does not exist or you do not have permission to see it.")
		return
	}
	switch {
	case sub == "" && r.Method == http.MethodGet:
		reply(w, map[string]any{"key": is.Key, "fields": map[string]any{"summary": is.Summary, "description": is.Description,
			"labels": is.Labels, "project": map[string]any{"key": is.Project}, "reporter": s.user(is.Reporter)}})
	case sub == "comment" && r.Method == http.MethodPost:
		var in struct {
			Body string `json:"body"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Body == "" {
			fail(w, http.StatusBadRequest, "comment body is required")
			return
		}
		s.comments[key] = append(s.comments[key], Comment{Author: s.SelfID, Body: in.Body})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1"})
	case sub == "remotelink" && r.Method == http.MethodPost:
		var in struct {
			GlobalID string `json:"globalId"`
			Object   struct {
				URL, Title, Summary string
				Status              struct {
					Resolved bool `json:"resolved"`
				} `json:"status"`
			} `json:"object"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Object.URL == "" || in.Object.Title == "" {
			fail(w, http.StatusBadRequest, "object.url and object.title are required")
			return
		}
		l := Link{GlobalID: in.GlobalID, URL: in.Object.URL, Title: in.Object.Title, Summary: in.Object.Summary, Resolved: in.Object.Status.Resolved}
		i := slices.IndexFunc(s.links[key], func(x Link) bool { return in.GlobalID != "" && x.GlobalID == in.GlobalID })
		if i >= 0 {
			s.links[key][i] = l
		} else {
			s.links[key] = append(s.links[key], l)
		}
		reply(w, map[string]any{"id": 1})
	default:
		fail(w, http.StatusNotFound, "no such resource")
	}
}

// user renders an account the way Jira Cloud does (Data Center: name).
func (s *Server) user(id string) map[string]any {
	if s.Email == "" {
		return map[string]any{"name": id}
	}
	return map[string]any{"accountId": id, "accountType": "atlassian"}
}

// LabelWebhook is a signed jira:issue_updated webhook in which sender
// added labels to key.
func (s *Server) LabelWebhook(ctx context.Context, secret, delivery, key, sender string, from, to []string) *http.Request {
	return s.webhook(ctx, secret, delivery, map[string]any{"webhookEvent": "jira:issue_updated", "user": s.user(sender),
		"issue": map[string]any{"key": key},
		"changelog": map[string]any{"items": []map[string]any{{"field": "labels",
			"fromString": strings.Join(from, " "), "toString": strings.Join(to, " ")}}}})
}

// CommentWebhook is a signed comment_created webhook.
func (s *Server) CommentWebhook(ctx context.Context, secret, delivery, key, sender, body string) *http.Request {
	return s.webhook(ctx, secret, delivery, map[string]any{"webhookEvent": "comment_created",
		"issue": map[string]any{"key": key}, "comment": map[string]any{"body": body, "author": s.user(sender)}})
}

func (s *Server) webhook(ctx context.Context, secret, delivery string, payload map[string]any) *http.Request {
	raw, _ := json.Marshal(payload)
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/hooks/jira/x", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	if secret != "" {
		r.Header.Set(jira.HeaderSignature, jira.Sign([]byte(secret), raw))
	}
	if delivery != "" {
		r.Header.Set(jira.HeaderDelivery, delivery)
	}
	return r
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errorMessages": []string{msg}})
}
