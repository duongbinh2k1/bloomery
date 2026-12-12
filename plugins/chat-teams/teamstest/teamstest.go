// Package teamstest is an in-memory Microsoft Teams for tests: it serves
// the Entra token endpoint, the Bot Connector's OpenID metadata and keys,
// and the Bot Connector conversation API, records cards and replies, and
// builds signed activities the way the Bot Connector sends them.
package teamstest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	teams "github.com/duongbinh2k1/bloomery/plugins/chat-teams"
)

// Message is a posted card in its latest form.
type Message struct {
	Conversation string
	ActivityID   string
	Summary      string
	Card         map[string]any
	Updates      int
}

// Server is a fake Teams: Entra, the Bot Connector and its OpenID keys.
type Server struct {
	*httptest.Server
	AppID    string
	Password string
	Tenant   string

	key, forger *rsa.PrivateKey

	mu         sync.Mutex
	openIDDown bool
	seq        int
	tokens     int
	channels   map[string]bool
	messages   map[string]*Message // by conversation/activity
	order      []string
	replies    map[string][]string // conversation → reply texts
}

// keyID names the signing key in the key set.
const keyID = "fake-key"

// New starts a fake for one bot in one tenant with the given channels.
func New(appID, password, tenant string, channels ...string) *Server {
	s := &Server{AppID: appID, Password: password, Tenant: tenant, key: newKey(), forger: newKey(),
		channels: map[string]bool{}, messages: map[string]*Message{}, replies: map[string][]string{}}
	for _, c := range channels {
		s.channels[c] = true
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

func newKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

// Config is the provider configuration pointing at the fake; passwordEnv
// names the variable holding Password.
func (s *Server) Config(passwordEnv string) map[string]any {
	return map[string]any{"appID": s.AppID, "tenantID": s.Tenant, "appPasswordEnv": passwordEnv,
		"serviceURL": s.ServiceURL(), "tokenURL": s.URL + "/token", "openIDURL": s.URL + "/openid"}
}

// ServiceURL is the Bot Connector base.
func (s *Server) ServiceURL() string { return s.URL + "/connector/" }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/openid":
		s.mu.Lock()
		down := s.openIDDown
		s.mu.Unlock()
		if down {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		reply(w, http.StatusOK, map[string]any{"issuer": teams.Issuer, "jwks_uri": s.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"}})
	case r.URL.Path == "/keys":
		reply(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &s.key.PublicKey, KeyID: keyID, Algorithm: string(jose.RS256), Use: "sig"}}})
	case r.URL.Path == "/token":
		s.token(w, r)
	case strings.HasPrefix(r.URL.Path, "/connector/v3/conversations"):
		if r.Header.Get("Authorization") != "Bearer "+s.accessToken() {
			reply(w, http.StatusUnauthorized, apiError("Unauthorized"))
			return
		}
		s.connector(w, r, strings.TrimPrefix(r.URL.EscapedPath(), "/connector/v3/conversations"))
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) accessToken() string { return "access-" + s.AppID }

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "client_credentials" ||
		r.Form.Get("client_id") != s.AppID || r.Form.Get("client_secret") != s.Password ||
		r.Form.Get("scope") != "https://api.botframework.com/.default" {
		reply(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		return
	}
	s.mu.Lock()
	s.tokens++
	s.mu.Unlock()
	reply(w, http.StatusOK, map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": s.accessToken()})
}

func apiError(code string) map[string]any {
	return map[string]any{"error": map[string]string{"code": code, "message": code}}
}

// connector serves POST /v3/conversations, PUT and POST
// /v3/conversations/{id}/activities/{id}.
func (s *Server) connector(w http.ResponseWriter, r *http.Request, rest string) {
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		reply(w, http.StatusBadRequest, apiError("BadSyntax"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rest == "" && r.Method == http.MethodPost {
		cd, _ := in["channelData"].(map[string]any)
		ch, _ := dig(cd, "channel", "id").(string)
		tenant, _ := dig(cd, "tenant", "id").(string)
		act, _ := in["activity"].(map[string]any)
		if !s.channels[ch] || tenant != s.Tenant || in["isGroup"] != true || act == nil {
			reply(w, http.StatusNotFound, apiError("ConversationNotFound"))
			return
		}
		s.seq++
		id := fmt.Sprintf("%d", 1700000000000+s.seq)
		m := &Message{Conversation: ch + ";messageid=" + id, ActivityID: id}
		fill(m, act)
		s.messages[m.Conversation+"/"+id] = m
		s.order = append(s.order, m.Conversation+"/"+id)
		reply(w, http.StatusCreated, map[string]any{"id": m.Conversation, "activityId": id})
		return
	}
	conv, act, ok := strings.Cut(strings.TrimPrefix(rest, "/"), "/activities/")
	if !ok {
		reply(w, http.StatusNotFound, apiError("NotFound"))
		return
	}
	conv = unescape(conv)
	switch r.Method {
	case http.MethodPut:
		m, ok := s.messages[conv+"/"+unescape(act)]
		if !ok {
			reply(w, http.StatusNotFound, apiError("ActivityNotFound"))
			return
		}
		fill(m, in)
		m.Updates++
		reply(w, http.StatusOK, map[string]any{"id": m.ActivityID})
	case http.MethodPost:
		text, _ := in["text"].(string)
		s.replies[conv] = append(s.replies[conv], text)
		reply(w, http.StatusOK, map[string]any{"id": "reply"})
	default:
		reply(w, http.StatusMethodNotAllowed, apiError("MethodNotAllowed"))
	}
}

func unescape(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func dig(m map[string]any, keys ...string) any {
	var v any = m
	for _, k := range keys {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = mm[k]
	}
	return v
}

func fill(m *Message, act map[string]any) {
	m.Summary, _ = act["summary"].(string)
	m.Card = nil
	atts, _ := act["attachments"].([]any)
	if len(atts) == 1 {
		m.Card, _ = dig(atts[0].(map[string]any), "content").(map[string]any)
	}
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Messages returns posted cards, oldest first.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Message, len(s.order))
	for i, k := range s.order {
		out[i] = *s.messages[k]
	}
	return out
}

// Replies returns the texts the bot sent in conversation.
func (s *Server) Replies(conversation string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.replies[conversation]...)
}

// SetOpenIDDown makes the OpenID metadata answer 503 while down is true.
func (s *Server) SetOpenIDDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openIDDown = down
}

// Tokens is how many access tokens were issued.
func (s *Server) Tokens() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens
}

// Claims are a Bot Connector token's claims.
type Claims struct {
	Issuer     string
	Audience   string
	ServiceURL string
	Expiry     time.Time
	NotBefore  time.Time
}

// Claims returns valid claims for a token sent now.
func (s *Server) Claims() Claims {
	now := time.Now()
	return Claims{Issuer: teams.Issuer, Audience: s.AppID, ServiceURL: s.ServiceURL(),
		Expiry: now.Add(time.Hour), NotBefore: now.Add(-time.Minute)}
}

// Sign signs c with the key the OpenID metadata names.
func (s *Server) Sign(c Claims) string { return sign(s.key, c) }

// Forge signs c with another key under the same key id.
func (s *Server) Forge(c Claims) string { return sign(s.forger, c) }

func sign(key *rsa.PrivateKey, c Claims) string {
	sig, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: keyID}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		panic(err)
	}
	raw, err := jwt.Signed(sig).Claims(map[string]any{"iss": c.Issuer, "aud": c.Audience, "serviceurl": c.ServiceURL,
		"exp": c.Expiry.Unix(), "nbf": c.NotBefore.Unix()}).Serialize()
	if err != nil {
		panic(err)
	}
	return raw
}

// Activity returns an activity from user (an Entra object id) in the
// tenant, as Teams sends it; kind is "invoke" or "message".
func (s *Server) Activity(kind, user string) map[string]any {
	s.mu.Lock()
	s.seq++
	id := fmt.Sprintf("act-%d", s.seq)
	s.mu.Unlock()
	return map[string]any{"type": kind, "id": id, "channelId": "msteams", "serviceUrl": s.ServiceURL(),
		"from":         map[string]any{"id": "29:" + user, "aadObjectId": user},
		"conversation": map[string]any{"id": "19:general@thread.tacv2;messageid=1"},
		"recipient":    map[string]any{"id": "28:" + s.AppID},
		"channelData":  map[string]any{"tenant": map[string]any{"id": s.Tenant}}}
}

// Request builds the POST of act to target with token.
func Request(target string, act map[string]any, token string) *http.Request {
	raw, err := json.Marshal(act)
	if err != nil {
		panic(err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		panic(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

// Execute builds the signed invoke of user pressing the Action.Execute
// action of a card, with the card's inputs.
func (s *Server) Execute(target, user string, action map[string]any, inputs map[string]string) *http.Request {
	data := map[string]any{}
	if d, ok := action["data"].(map[string]any); ok {
		maps.Copy(data, d)
	}
	for k, v := range inputs {
		data[k] = v
	}
	act := s.Activity("invoke", user)
	act["name"] = "adaptiveCard/action"
	act["value"] = map[string]any{"action": map[string]any{"type": "Action.Execute", "verb": action["verb"], "data": data},
		"trigger": "manual"}
	return Request(target, act, s.Sign(s.Claims()))
}

// Say builds the signed message user sends the bot.
func (s *Server) Say(target, user, text string) *http.Request {
	act := s.Activity("message", user)
	act["text"] = text
	return Request(target, act, s.Sign(s.Claims()))
}

// Action finds the Action.Execute with verb in card. topLevel tells
// whether it is a button of the card itself rather than inside an
// Action.ShowCard (a form with inputs).
func Action(card map[string]any, verb string) (action map[string]any, topLevel bool, ok bool) {
	acts, _ := card["actions"].([]any)
	for _, a := range acts {
		am, _ := a.(map[string]any)
		if am["type"] == "Action.Execute" && am["verb"] == verb {
			return am, true, true
		}
		if sub, _ := am["card"].(map[string]any); am["type"] == "Action.ShowCard" && sub != nil {
			if found, _, ok := Action(sub, verb); ok {
				return found, false, true
			}
		}
	}
	return nil, false, false
}

// Input returns the Input.Text with id in card or its shown cards.
func Input(card map[string]any, id string) (map[string]any, bool) {
	body, _ := card["body"].([]any)
	for _, b := range body {
		if bm, _ := b.(map[string]any); bm["type"] == "Input.Text" && bm["id"] == id {
			return bm, true
		}
	}
	acts, _ := card["actions"].([]any)
	for _, a := range acts {
		if sub, _ := a.(map[string]any)["card"].(map[string]any); sub != nil {
			if in, ok := Input(sub, id); ok {
				return in, true
			}
		}
	}
	return nil, false
}

// AllText joins every text of card.
func AllText(card map[string]any) string {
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
	walk(card)
	return b.String()
}
