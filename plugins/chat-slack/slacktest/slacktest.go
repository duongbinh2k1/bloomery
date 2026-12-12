// Package slacktest is an in-memory Slack Web API for tests: it records
// posted and updated messages, opened modals and response_url replies, and
// builds signed callbacks the way Slack sends them.
package slacktest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	slack "github.com/duongbinh2k1/bloomery/plugins/chat-slack"
)

// Message is a posted message in its latest form.
type Message struct {
	Channel string
	TS      string
	Text    string
	Blocks  []map[string]any
	Updates int
}

// Server is a fake Slack.
type Server struct {
	*httptest.Server
	Token  string
	Secret string

	mu        sync.Mutex
	seq       int
	channels  map[string]bool
	messages  map[string]*Message // by channel/ts
	order     []string
	views     []map[string]any
	responses map[string][]string // response_url id → texts
}

// New starts a fake Slack accepting token, with one channel per name.
func New(token, secret string, channels ...string) *Server {
	s := &Server{Token: token, Secret: secret, channels: map[string]bool{}, messages: map[string]*Message{}, responses: map[string][]string{}}
	for _, c := range channels {
		s.channels[c] = true
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// APIURL is the Web API base to configure the provider with.
func (s *Server) APIURL() string { return s.URL + "/api" }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if id, ok := strings.CutPrefix(r.URL.Path, "/respond/"); ok {
		var in struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.mu.Lock()
		s.responses[id] = append(s.responses[id], in.Text)
		s.mu.Unlock()
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.Token {
		reply(w, map[string]any{"ok": false, "error": "invalid_auth"})
		return
	}
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		reply(w, map[string]any{"ok": false, "error": "invalid_json"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch strings.TrimPrefix(r.URL.Path, "/api/") {
	case "chat.postMessage":
		ch, _ := in["channel"].(string)
		if !s.channels[ch] {
			reply(w, map[string]any{"ok": false, "error": "channel_not_found"})
			return
		}
		s.seq++
		ts := fmt.Sprintf("1700000000.%06d", s.seq)
		m := &Message{Channel: ch, TS: ts}
		fill(m, in)
		s.messages[ch+"/"+ts] = m
		s.order = append(s.order, ch+"/"+ts)
		reply(w, map[string]any{"ok": true, "channel": ch, "ts": ts})
	case "chat.update":
		ch, _ := in["channel"].(string)
		ts, _ := in["ts"].(string)
		m, ok := s.messages[ch+"/"+ts]
		if !ok {
			reply(w, map[string]any{"ok": false, "error": "message_not_found"})
			return
		}
		fill(m, in)
		m.Updates++
		reply(w, map[string]any{"ok": true, "channel": ch, "ts": ts})
	case "views.open":
		v, _ := in["view"].(map[string]any)
		if in["trigger_id"] == "" || v == nil {
			reply(w, map[string]any{"ok": false, "error": "invalid_arguments"})
			return
		}
		s.views = append(s.views, v)
		reply(w, map[string]any{"ok": true, "view": map[string]any{"id": "V" + strconv.Itoa(len(s.views))}})
	default:
		reply(w, map[string]any{"ok": false, "error": "unknown_method"})
	}
}

func fill(m *Message, in map[string]any) {
	m.Text, _ = in["text"].(string)
	m.Blocks = nil
	if bs, ok := in["blocks"].([]any); ok {
		for _, b := range bs {
			if bm, ok := b.(map[string]any); ok {
				m.Blocks = append(m.Blocks, bm)
			}
		}
	}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// Messages returns posted messages, oldest first.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Message, len(s.order))
	for i, k := range s.order {
		out[i] = *s.messages[k]
	}
	return out
}

// Views returns opened modals.
func (s *Server) Views() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.views...)
}

// Responses returns what was posted to the response_url named id.
func (s *Server) Responses(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.responses[id]...)
}

// ResponseURL is a response_url the fake records under id.
func (s *Server) ResponseURL(id string) string { return s.URL + "/respond/" + id }

// Button returns the value of the button with actionID in m.
func Button(m Message, actionID string) (string, bool) {
	for _, b := range m.Blocks {
		els, _ := b["elements"].([]any)
		for _, e := range els {
			if em, ok := e.(map[string]any); ok && em["action_id"] == actionID {
				v, _ := em["value"].(string)
				return v, true
			}
		}
	}
	return "", false
}

// AllText joins the text of every block of m.
func AllText(m Message) string {
	var b strings.Builder
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if s, ok := t["text"].(string); ok {
				b.WriteString(s + "\n")
			}
			for _, x := range t {
				walk(x)
			}
		case []any:
			for _, x := range t {
				walk(x)
			}
		}
	}
	for _, bl := range m.Blocks {
		walk(bl)
	}
	return b.String()
}

// Click builds the signed block_actions callback of user pressing the
// button actionID with value; responseID names its response_url.
func (s *Server) Click(target, user, actionID, value, responseID string) *http.Request {
	pl := map[string]any{"type": "block_actions", "trigger_id": "trigger-" + responseID,
		"response_url": s.ResponseURL(responseID), "user": map[string]any{"id": user},
		"actions": []any{map[string]any{"action_id": actionID, "value": value}}}
	return s.payload(target, pl)
}

// Submit builds the signed view_submission of the modal view with comment.
func (s *Server) Submit(target, user string, view map[string]any, comment string) *http.Request {
	v := map[string]any{"callback_id": view["callback_id"], "private_metadata": view["private_metadata"],
		"state": map[string]any{"values": map[string]any{"comment": map[string]any{"comment": map[string]any{"value": comment}}}}}
	return s.payload(target, map[string]any{"type": "view_submission", "user": map[string]any{"id": user}, "view": v})
}

func (s *Server) payload(target string, pl map[string]any) *http.Request {
	raw, _ := json.Marshal(pl)
	return s.Signed(target, url.Values{"payload": {string(raw)}}, time.Now())
}

// Command builds the signed slash command /bloomery text sent by user.
func (s *Server) Command(target, user, text string) *http.Request {
	return s.Signed(target, url.Values{"command": {"/bloomery"}, "text": {text}, "user_id": {user}, "team_id": {"T1"}}, time.Now())
}

// Signed builds a form POST to target signed at t.
func (s *Server) Signed(target string, form url.Values, t time.Time) *http.Request {
	body := []byte(form.Encode())
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		panic(err)
	}
	ts := strconv.FormatInt(t.Unix(), 10)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Slack-Request-Timestamp", ts)
	req.Header.Set("X-Slack-Signature", slack.SignatureHeader(s.Secret, ts, body))
	return req
}

// Read returns the body of resp and closes it.
func Read(resp *http.Response) string {
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}
