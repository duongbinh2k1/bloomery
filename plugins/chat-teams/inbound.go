package teams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// Issuer is the issuer of every token the Bot Connector sends a bot.
const Issuer = "https://api.botframework.com"

// keysMaxAge is how long the OpenID metadata (and with it the key set) is
// kept before it is read again; Microsoft asks for at least daily.
const keysMaxAge = 24 * time.Hour

// refreshRetry is how soon a failed metadata refresh is tried again.
const refreshRetry = 5 * time.Minute

// Channel and activity identifiers.
const (
	channelTeams     = "msteams"
	activityInvoke   = "invoke"
	activityMessage  = "message"
	invokeCardAction = "adaptiveCard/action"
)

// Reply routes: how WriteReply answers.
const (
	replyVia          = "via"
	viaInvoke         = "invoke"  // the HTTP response of an Action.Execute
	viaMessage        = "message" // a reply activity to a message sent to the bot
	replyService      = "serviceURL"
	replyConversation = "conversation"
	replyActivity     = "activity"
)

// tokenVerifier checks Bot Connector tokens with the keys named by the
// OpenID metadata, read when the verifier was built.
type tokenVerifier struct {
	verifier *oidc.IDTokenVerifier
	built    time.Time
}

// verifierFor returns the token verifier, reading the OpenID metadata on
// first use and once it is older than keysMaxAge. When a refresh fails the
// previous verifier stays in use (its key set refreshes itself) and the
// metadata is tried again after refreshRetry.
func (p *Provider) verifierFor(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	p.verifierMu.Lock()
	defer p.verifierMu.Unlock()
	if p.verifier != nil && p.now().Sub(p.verifier.built) < keysMaxAge {
		return p.verifier.verifier, nil
	}
	v, err := p.newVerifier(ctx)
	if err != nil {
		if p.verifier == nil {
			return nil, err
		}
		p.verifier.built = p.now().Add(refreshRetry - keysMaxAge)
		return p.verifier.verifier, nil
	}
	p.verifier = &tokenVerifier{verifier: v, built: p.now()}
	return v, nil
}

// newVerifier reads the OpenID metadata and builds a verifier over the
// key set it names.
func (p *Provider) newVerifier(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.openID, nil)
	if err != nil {
		return nil, fmt.Errorf("chat teams: %w", err)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("chat teams: OpenID metadata: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var meta struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("chat teams: OpenID metadata: HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&meta); err != nil {
		return nil, fmt.Errorf("chat teams: OpenID metadata: %w", err)
	}
	if !httpURL(meta.JWKSURI) {
		return nil, fmt.Errorf("chat teams: OpenID metadata: jwks_uri %q is not an http(s) URL", meta.JWKSURI)
	}
	// The key set fetches keys lazily, after this request is over.
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.WithoutCancel(ctx), p.http), meta.JWKSURI)
	return oidc.NewVerifier(Issuer, keys, &oidc.Config{ClientID: p.appID, Now: p.now}), nil
}

// activity is the part of a Bot Framework activity the provider reads.
type activity struct {
	Type       string `json:"type"`
	Name       string `json:"name"`
	ID         string `json:"id"`
	ServiceURL string `json:"serviceUrl"`
	ChannelID  string `json:"channelId"`
	Text       string `json:"text"`
	From       struct {
		ID          string `json:"id"`
		AADObjectID string `json:"aadObjectId"`
	} `json:"from"`
	Conversation struct {
		ID string `json:"id"`
	} `json:"conversation"`
	ChannelData struct {
		Tenant struct {
			ID string `json:"id"`
		} `json:"tenant"`
	} `json:"channelData"`
	Value struct {
		Action struct {
			Type string     `json:"type"`
			Verb string     `json:"verb"`
			Data actionData `json:"data"`
		} `json:"action"`
	} `json:"value"`
}

// actionData is what an Action.Execute sends: the approval it was
// rendered for, merged with the card's inputs.
type actionData struct {
	Ref            *chat.ApprovalRef `json:"ref"`
	ApproveComment string            `json:"approveComment"`
	RejectComment  string            `json:"rejectComment"`
}

// verify authenticates an activity: a Bot Connector token for this bot
// whose serviceurl claim is the activity's, from Teams in this tenant.
func (p *Provider) verify(r *http.Request) (activity, error) {
	ctx := r.Context()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return activity{}, fmt.Errorf("chat teams: read request: %w", err)
	}
	if len(body) > maxBody {
		return activity{}, fmt.Errorf("%w: body too large", chat.ErrUnauthenticated)
	}
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		return activity{}, fmt.Errorf("%w: no bearer token", chat.ErrUnauthenticated)
	}
	v, err := p.verifierFor(ctx)
	if err != nil {
		return activity{}, err
	}
	tok, err := v.Verify(ctx, raw)
	if err != nil {
		return activity{}, fmt.Errorf("%w: %w", chat.ErrUnauthenticated, err)
	}
	var claims struct {
		ServiceURL string `json:"serviceurl"`
	}
	if err := tok.Claims(&claims); err != nil {
		return activity{}, fmt.Errorf("%w: claims: %w", chat.ErrUnauthenticated, err)
	}
	var act activity
	if err := json.Unmarshal(body, &act); err != nil {
		return activity{}, fmt.Errorf("chat teams: parse activity: %w", err)
	}
	if claims.ServiceURL == "" || trimSlash(claims.ServiceURL) != trimSlash(act.ServiceURL) {
		return activity{}, fmt.Errorf("%w: serviceUrl does not match the token", chat.ErrUnauthenticated)
	}
	if act.ChannelID != channelTeams {
		return activity{}, fmt.Errorf("%w: channel %q is not Teams", chat.ErrUnauthenticated, act.ChannelID)
	}
	if !strings.EqualFold(act.ChannelData.Tenant.ID, p.tenantID) {
		return activity{}, fmt.Errorf("%w: tenant %q is not the configured one", chat.ErrUnauthenticated, act.ChannelData.Tenant.ID)
	}
	return act, nil
}

func trimSlash(s string) string { return strings.TrimRight(s, "/") }

// ReadInbound implements chat.Provider.
func (p *Provider) ReadInbound(_ context.Context, r *http.Request) (chat.Interaction, error) {
	act, err := p.verify(r)
	if err != nil {
		return chat.Interaction{}, err
	}
	switch {
	case act.Type == activityInvoke && act.Name == invokeCardAction:
		return cardAction(act)
	case act.Type == activityMessage:
		return message(act)
	}
	return chat.Interaction{}, chat.ErrIgnored // installs, member changes, reactions
}

// sender is the person's Microsoft Entra object id: stable, the same in
// every chat and channel of the tenant, and what mentions accept. Identity
// links store it lowercased.
func sender(act activity) (string, error) {
	id := act.From.AADObjectID
	if id == "" {
		return "", errors.New("chat teams: activity has no from.aadObjectId")
	}
	return id, nil
}

// cardAction maps an Action.Execute to a decision.
func cardAction(act activity) (chat.Interaction, error) {
	a := act.Value.Action
	if a.Type != "Action.Execute" || (a.Verb != verbApprove && a.Verb != verbReject) {
		return chat.Interaction{}, chat.ErrIgnored
	}
	if a.Data.Ref == nil {
		return chat.Interaction{}, errors.New("chat teams: card action carries no approval")
	}
	from, err := sender(act)
	if err != nil {
		return chat.Interaction{}, err
	}
	in := chat.Interaction{Kind: chat.KindApprove, Sender: from, Ref: *a.Data.Ref, Comment: a.Data.ApproveComment,
		Reply: map[string]string{replyVia: viaInvoke}}
	if a.Verb == verbReject {
		in.Kind, in.Comment = chat.KindReject, a.Data.RejectComment
	}
	return in, nil
}

// atTag is a mention in message text; Teams puts the bot's own name there
// when someone @mentions it in a channel.
var atTag = regexp.MustCompile(`(?s)<at>.*?</at>`)

// message reads a message to the bot: "link <code>" (optionally after
// "/bloomery", the form `bloomery identity link` prints) or anything else
// for help.
func message(act activity) (chat.Interaction, error) {
	from, err := sender(act)
	if err != nil {
		return chat.Interaction{}, err
	}
	in := chat.Interaction{Kind: chat.KindHelp, Sender: from, Reply: map[string]string{replyVia: viaMessage,
		replyService: act.ServiceURL, replyConversation: act.Conversation.ID, replyActivity: act.ID}}
	fields := strings.Fields(atTag.ReplaceAllString(act.Text, " "))
	if len(fields) > 0 && (strings.EqualFold(fields[0], "/bloomery") || strings.EqualFold(fields[0], "bloomery")) {
		fields = fields[1:]
	}
	if len(fields) == 2 && strings.EqualFold(fields[0], "link") {
		in.Kind, in.Code = chat.KindLink, fields[1]
	}
	return in, nil
}

// Invoke response types (Universal Action Model).
const (
	invokeMessage = "application/vnd.microsoft.activity.message"
	invokeError   = "application/vnd.microsoft.error"
)

// WriteReply implements chat.Provider.
func (p *Provider) WriteReply(ctx context.Context, w http.ResponseWriter, in chat.Interaction, reply chat.Reply) {
	switch in.Reply[replyVia] {
	case viaInvoke:
		// Teams shows the answer to the person who clicked only.
		body := map[string]any{"statusCode": http.StatusOK, "type": invokeMessage, "value": reply.Text}
		if reply.Failed {
			body = map[string]any{"statusCode": http.StatusBadRequest, "type": invokeError,
				"value": map[string]string{"code": "BadRequest", "message": reply.Text}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	default:
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		p.replyTo(ctx, in, reply.Text)
	}
}

// replyTo answers a message in its conversation. The service URL came
// with the activity and matched its token's serviceurl claim; it must also
// be on the configured Bot Connector's host, since the bot's token goes
// with the reply.
func (p *Provider) replyTo(ctx context.Context, in chat.Interaction, text string) {
	service, conv, id := in.Reply[replyService], in.Reply[replyConversation], in.Reply[replyActivity]
	if !p.connectorURL(service) || conv == "" || id == "" {
		return
	}
	// The decision or link is recorded; a lost confirmation is all that
	// can go wrong here.
	_ = p.call(ctx, http.MethodPost, activityURL(service, conv, id),
		map[string]any{"type": activityMessage, "text": text, "replyToId": id}, nil)
}

// connectorURL tells whether s is on the configured Bot Connector (same
// scheme and host; regional paths differ).
func (p *Provider) connectorURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	c, err := url.Parse(p.service)
	return err == nil && u.Scheme == c.Scheme && strings.EqualFold(u.Host, c.Host)
}
