package slack

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// maxSkew is how old a signed request may be (Slack recommends five minutes).
const maxSkew = 5 * time.Minute

// Reply routes: how WriteReply answers.
const (
	replyVia      = "via"
	viaCommand    = "command" // the HTTP response of a slash command
	viaAction     = "action"  // a POST to the button's response_url
	viaView       = "view"    // the HTTP response of a modal submission
	replyResponse = "responseURL"
)

// verify checks the request signature and returns the body.
func (p *Provider) verify(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("chat slack: read request: %w", err)
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("%w: body too large", chat.ErrUnauthenticated)
	}
	ts := r.Header.Get("X-Slack-Request-Timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: bad timestamp", chat.ErrUnauthenticated)
	}
	if skew := p.now().Sub(time.Unix(sec, 0)); math.Abs(float64(skew)) > float64(maxSkew) {
		return nil, fmt.Errorf("%w: stale timestamp", chat.ErrUnauthenticated)
	}
	secret, err := p.secret.Get(r.Context())
	if err != nil {
		return nil, fmt.Errorf("chat slack: signing secret: %w", err)
	}
	got, ok := strings.CutPrefix(r.Header.Get("X-Slack-Signature"), "v0=")
	sig, err := hex.DecodeString(got)
	if !ok || err != nil || !hmac.Equal(sig, Sign(secret, ts, body)) {
		return nil, fmt.Errorf("%w: bad signature", chat.ErrUnauthenticated)
	}
	return body, nil
}

// Sign computes Slack's v0 request signature (raw bytes).
func Sign(secret, timestamp string, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("v0:" + timestamp + ":"))
	m.Write(body)
	return m.Sum(nil)
}

// SignatureHeader formats a signature as Slack sends it.
func SignatureHeader(secret, timestamp string, body []byte) string {
	return "v0=" + hex.EncodeToString(Sign(secret, timestamp, body))
}

// payload is the part of an interaction payload the provider reads.
type payload struct {
	Type        string `json:"type"`
	TriggerID   string `json:"trigger_id"`
	ResponseURL string `json:"response_url"`
	User        struct {
		ID string `json:"id"`
	} `json:"user"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	} `json:"actions"`
	View struct {
		CallbackID      string `json:"callback_id"`
		PrivateMetadata string `json:"private_metadata"`
		State           struct {
			Values map[string]map[string]struct {
				Value string `json:"value"`
			} `json:"values"`
		} `json:"state"`
	} `json:"view"`
}

// modalMeta round-trips through the decision modal.
type modalMeta struct {
	Ref         chat.ApprovalRef `json:"ref"`
	ResponseURL string           `json:"responseURL,omitempty"`
}

// ReadInbound implements chat.Provider.
func (p *Provider) ReadInbound(ctx context.Context, r *http.Request) (chat.Interaction, error) {
	body, err := p.verify(r)
	if err != nil {
		return chat.Interaction{}, err
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return chat.Interaction{}, fmt.Errorf("chat slack: parse form: %w", err)
	}
	if raw := form.Get("payload"); raw != "" {
		var pl payload
		if err := json.Unmarshal([]byte(raw), &pl); err != nil {
			return chat.Interaction{}, fmt.Errorf("chat slack: parse payload: %w", err)
		}
		return p.interaction(ctx, pl)
	}
	if form.Get("command") != "" {
		return command(form), nil
	}
	return chat.Interaction{}, chat.ErrIgnored
}

// command reads a slash command: "link <code>" or anything else for help.
func command(form url.Values) chat.Interaction {
	in := chat.Interaction{Kind: chat.KindHelp, Sender: form.Get("user_id"), Reply: map[string]string{replyVia: viaCommand}}
	fields := strings.Fields(form.Get("text"))
	if len(fields) == 2 && strings.EqualFold(fields[0], "link") {
		in.Kind, in.Code = chat.KindLink, fields[1]
	}
	return in
}

func (p *Provider) interaction(ctx context.Context, pl payload) (chat.Interaction, error) {
	switch pl.Type {
	case "block_actions":
		if len(pl.Actions) != 1 {
			return chat.Interaction{}, chat.ErrIgnored
		}
		a := pl.Actions[0]
		if a.ActionID != actionApprove && a.ActionID != actionApproveComment && a.ActionID != actionReject {
			return chat.Interaction{}, chat.ErrIgnored // the Open run link
		}
		var ref chat.ApprovalRef
		if err := json.Unmarshal([]byte(a.Value), &ref); err != nil {
			return chat.Interaction{}, fmt.Errorf("chat slack: button value: %w", err)
		}
		switch a.ActionID {
		case actionReject:
			return chat.Interaction{}, p.openModal(ctx, rejectCallback, pl.TriggerID, modalMeta{Ref: ref, ResponseURL: pl.ResponseURL})
		case actionApproveComment:
			return chat.Interaction{}, p.openModal(ctx, approveCallback, pl.TriggerID, modalMeta{Ref: ref, ResponseURL: pl.ResponseURL})
		}
		return chat.Interaction{Kind: chat.KindApprove, Sender: pl.User.ID, Ref: ref,
			Reply: map[string]string{replyVia: viaAction, replyResponse: pl.ResponseURL}}, nil
	case "view_submission":
		kind := chat.KindReject
		switch pl.View.CallbackID {
		case rejectCallback:
		case approveCallback:
			kind = chat.KindApprove
		default:
			return chat.Interaction{}, chat.ErrIgnored
		}
		var meta modalMeta
		if err := json.Unmarshal([]byte(pl.View.PrivateMetadata), &meta); err != nil {
			return chat.Interaction{}, fmt.Errorf("chat slack: modal metadata: %w", err)
		}
		return chat.Interaction{Kind: kind, Sender: pl.User.ID, Ref: meta.Ref,
			Comment: pl.View.State.Values[commentBlock][commentAction].Value,
			Reply:   map[string]string{replyVia: viaView, replyResponse: meta.ResponseURL}}, nil
	}
	return chat.Interaction{}, chat.ErrIgnored
}

// openModal opens the modal that asks for a decision's comment.
func (p *Provider) openModal(ctx context.Context, callback, trigger string, meta modalMeta) error {
	view, err := decisionModal(callback, meta)
	if err != nil {
		return err
	}
	if err := p.call(ctx, "views.open", map[string]any{"trigger_id": trigger, "view": view}, nil); err != nil {
		return err
	}
	return chat.ErrHandled
}

// WriteReply implements chat.Provider.
func (p *Provider) WriteReply(ctx context.Context, w http.ResponseWriter, in chat.Interaction, reply chat.Reply) {
	switch in.Reply[replyVia] {
	case viaCommand:
		writeJSON(w, map[string]any{"response_type": "ephemeral", "text": reply.Text})
	case viaView:
		if reply.Failed {
			writeJSON(w, map[string]any{"response_action": "errors", "errors": map[string]string{commentBlock: clip(reply.Text, 150)}})
			return
		}
		ack(w) // an empty 200 closes the modal
		p.respond(ctx, in.Reply[replyResponse], reply.Text)
	default:
		ack(w)
		p.respond(ctx, in.Reply[replyResponse], reply.Text)
	}
}

// ack answers 200 at once: Slack waits at most three seconds, and the
// confirmation goes to the response_url after.
func ack(w http.ResponseWriter) {
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// respond posts an ephemeral message to a response_url. The URL came in a
// signed request (or the modal metadata Slack returns unchanged).
func (p *Provider) respond(ctx context.Context, responseURL, text string) {
	u, err := url.Parse(responseURL)
	if responseURL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return
	}
	raw, _ := json.Marshal(map[string]any{"response_type": "ephemeral", "replace_original": false, "text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return // the decision is recorded; only the confirmation is lost
	}
	_ = resp.Body.Close()
}
