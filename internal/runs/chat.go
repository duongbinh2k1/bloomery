package runs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/identity"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// ChatResolver returns the configured chat provider called name.
type ChatResolver func(name string) (chat.Provider, error)

// WithChat posts approval requests of projects with spec.chat and lets
// people decide them from chat (ADR 0037).
func WithChat(r ChatResolver) Option {
	return func(s *Service) { s.chat = r }
}

// Chat audit action and event.
const (
	AuditActionChatPost = "chat.post"
	EventApprovalPosted = "dev.bloomery.approval.posted"
)

// Chat delivery tuning.
const (
	DefaultChatPoll   = 2 * time.Second
	chatTimeout       = 15 * time.Second
	chatMaxAttempts   = 10
	chatBackoffBase   = 5 * time.Second
	chatBackoffCeil   = 30 * time.Minute
	chatErrorMaxBytes = 500
)

// ChatNotifier keeps approval messages in chat in step with their nodes:
// it posts one message per waiting visit and updates it as decisions
// arrive and when the visit stops waiting. Every server runs one; rows are
// claimed with SKIP LOCKED.
type ChatNotifier struct {
	svc  *Service
	poll time.Duration
	log  *slog.Logger
	now  func() time.Time
}

// NewChatNotifier returns a notifier for svc, which must have WithChat.
func NewChatNotifier(svc *Service, poll time.Duration, log *slog.Logger) *ChatNotifier {
	if poll <= 0 {
		poll = DefaultChatPoll
	}
	return &ChatNotifier{svc: svc, poll: poll, log: log, now: svc.now}
}

// Run works until ctx ends.
func (c *ChatNotifier) Run(ctx context.Context) {
	for ctx.Err() == nil {
		found, err := c.Step(ctx)
		if err != nil && ctx.Err() == nil {
			c.log.Warn("chat notifier", "err", err)
		}
		if found && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(c.poll):
		}
	}
}

// Step queues new waiting visits, then posts or updates one message; it
// reports whether it handled one. A failed call is retried with backoff.
func (c *ChatNotifier) Step(ctx context.Context) (bool, error) {
	now := c.now().UTC()
	if _, err := c.svc.store.Queries().EnqueueChatMessages(ctx, ts(now)); err != nil {
		return false, fmt.Errorf("queue chat messages: %w", err)
	}
	found := false
	err := c.svc.store.InTx(ctx, func(q *db.Queries) error {
		m, err := q.ClaimChatMessage(ctx, ts(now))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim chat message: %w", err)
		}
		found = true
		row, snap, st, err := engine.Load(ctx, q, m.RunID)
		if errors.Is(err, engine.ErrCorruptState) {
			// Back off instead of claiming the same message every tick
			// ahead of the others (ADR 0067).
			return c.fail(ctx, q, m, err, now)
		}
		if err != nil {
			return fmt.Errorf("load run: %w", err)
		}
		a, err := c.svc.approval(ctx, q, m, row, snap, st)
		if err != nil {
			return err
		}
		ref, err := c.deliver(ctx, m, a)
		if err != nil {
			return c.fail(ctx, q, m, err, now)
		}
		if err := q.MarkChatMessage(ctx, db.MarkChatMessageParams{NodeID: m.NodeID, Channel: ref.Channel,
			MessageID: pgtype.Text{String: ref.ID, Valid: true}, Approvals: int32(len(a.Decisions)),
			Closed: a.State != chat.StateWaiting, Now: ts(now)}); err != nil {
			return fmt.Errorf("mark chat message: %w", err)
		}
		if m.MessageID.Valid {
			return nil
		}
		return record(ctx, q, row, "server", AuditActionChatPost, EventApprovalPosted, map[string]any{
			"runId": a.Ref.RunID, "node": a.Ref.NodeKey, "visit": a.Ref.Visit,
			"provider": m.Provider, "channel": ref.Channel, "message": ref.ID}, now)
	})
	return found, err
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// deliver posts a or updates the message already posted.
func (c *ChatNotifier) deliver(ctx context.Context, m db.ChatMessage, a chat.Approval) (chat.MessageRef, error) {
	p, err := c.svc.chatProvider(m.Provider)
	if err != nil {
		return chat.MessageRef{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, chatTimeout)
	defer cancel()
	if m.MessageID.Valid {
		ref := chat.MessageRef{Channel: m.Channel, ID: m.MessageID.String}
		return ref, p.Update(cctx, ref, a)
	}
	return p.Post(cctx, m.Channel, a)
}

// fail records a failed delivery; a missing channel or message, or too
// many attempts, closes the row.
func (c *ChatNotifier) fail(ctx context.Context, q *db.Queries, m db.ChatMessage, cause error, now time.Time) error {
	attempts := int(m.Attempts) + 1
	closed := errors.Is(cause, chat.ErrNotFound) || attempts >= chatMaxAttempts
	backoff := min(chatBackoffBase<<min(attempts, 20), chatBackoffCeil)
	msg := cause.Error()
	if len(msg) > chatErrorMaxBytes {
		msg = msg[:chatErrorMaxBytes]
	}
	c.log.Warn("chat message not delivered", "run_id", audit.UUIDString(m.RunID), "node_id", audit.UUIDString(m.NodeID),
		"provider", m.Provider, "attempt", attempts, "gave_up", closed, "err", cause)
	if err := q.FailChatMessage(ctx, db.FailChatMessageParams{NodeID: m.NodeID, LastError: msg, Closed: closed,
		NextAttemptAt: ts(now.Add(backoff)), Now: ts(now)}); err != nil {
		return fmt.Errorf("record chat failure: %w", err)
	}
	return nil
}

func (s *Service) chatProvider(name string) (chat.Provider, error) {
	if s.chat == nil {
		return nil, fmt.Errorf("no chat providers are configured on this server")
	}
	return s.chat(name)
}

// approval renders the visit a message is about.
func (s *Service) approval(ctx context.Context, q *db.Queries, m db.ChatMessage, row db.Run, snap engine.Snapshot, st engine.RunState) (chat.Approval, error) {
	runID := audit.UUIDString(row.ID)
	node, ok := findNode(st, audit.UUIDString(m.NodeID))
	if !ok {
		return chat.Approval{}, fmt.Errorf("node %s of run %s is gone", audit.UUIDString(m.NodeID), runID)
	}
	spec := snap.Spec.Nodes[node.Key]
	a := chat.Approval{Ref: chat.ApprovalRef{RunID: runID, NodeKey: node.Key, Visit: node.Visit},
		Project: row.Project, Workflow: row.Workflow, Title: node.Key, TriggeredBy: row.TriggeredBy,
		Needed: requiredApprovals(snap, spec), Approved: approvals(st, node.ID), FormOnly: spec.Form != nil,
		State: chatState(row, node)}
	a.CommentRequired, _ = snap.Policy.Values[policyCommentRequired].(bool)
	if node.Visit > 1 {
		a.Title = fmt.Sprintf("%s (visit %d)", node.Key, node.Visit)
	}
	if spec.Approvers != nil {
		a.Role = spec.Approvers.Role
	}
	if s.publicURL != "" {
		a.URL = s.publicURL + "/runs/" + runID
	}
	for _, ap := range st.Approvals {
		if ap.NodeID == node.ID {
			a.Decisions = append(a.Decisions, chat.Decision{User: ap.UserID, Decision: ap.Decision, Comment: ap.Comment})
		}
	}
	if a.State != chat.StateWaiting || a.Role == "" {
		return a, nil
	}
	mentions, err := s.mentions(ctx, q, m.Provider, row, snap, st, node, a.Role)
	if err != nil {
		return chat.Approval{}, err
	}
	a.Mentions = mentions
	return a, nil
}

func chatState(row db.Run, node engine.Node) string {
	switch {
	case node.Status == engine.NodeSucceeded:
		return chat.StateApproved
	case node.Status == engine.NodeRejected:
		return chat.StateRejected
	case node.Status == engine.NodeWaitingApproval && row.Status == string(engine.RunRunning):
		return chat.StateWaiting
	default:
		return chat.StateClosed
	}
}

// mentions are the linked chat ids of role holders who may still decide.
func (s *Service) mentions(ctx context.Context, q *db.Queries, provider string, row db.Run, snap engine.Snapshot, st engine.RunState, node engine.Node, role string) ([]string, error) {
	holders, err := s.roleHolders(ctx, row.Project, resource.SourcePack(snap.WorkflowSource), role)
	if err != nil {
		return nil, err
	}
	if holders, err = roleMembers(ctx, q, holders, s.now()); err != nil {
		return nil, err
	}
	var users []string
	for _, u := range holders {
		if _, err := s.mayDecide(ctx, u, row, snap, st, node, engine.DecisionApprove); err == nil && !decided(st, node.ID, u) {
			users = append(users, u)
		}
	}
	if len(users) == 0 {
		return nil, nil
	}
	links, err := q.IdentitiesOfUsers(ctx, db.IdentitiesOfUsersParams{Provider: provider, Users: users})
	if err != nil {
		return nil, fmt.Errorf("look up chat identities: %w", err)
	}
	out := make([]string, 0, len(links))
	for _, l := range links {
		out = append(out, l.Login)
	}
	slices.Sort(out)
	return out, nil
}

// HandleChat acts on a verified chat interaction and says what to tell
// the sender (ADR 0037). Decisions go through DecideVisit as the user the
// sender's chat id is linked to.
func (s *Service) HandleChat(ctx context.Context, provider string, in chat.Interaction) chat.Reply {
	if s.identities == nil {
		return chat.Reply{Text: "Identity links are not enabled on this server.", Failed: true}
	}
	linkHelp := fmt.Sprintf("Your %s member id is %s. Link it to your Bloomery user: run `bloomery identity link %s --login %s`, then send `/bloomery link <code>` here.",
		provider, in.Sender, provider, in.Sender)
	switch in.Kind {
	case chat.KindHelp:
		return chat.Reply{Text: linkHelp}
	case chat.KindLink:
		l, err := s.identities.Redeem(ctx, provider, in.Sender, in.Code)
		if err != nil {
			return chat.Reply{Text: "That code is not valid for you: it may have expired or been made for another member id. " + linkHelp, Failed: true}
		}
		return chat.Reply{Text: fmt.Sprintf("Linked to %s. You can now decide approvals here.", l.User)}
	case chat.KindApprove, chat.KindReject:
	default:
		return chat.Reply{Text: "Unknown request.", Failed: true}
	}
	user, err := s.identities.UserFor(ctx, provider, in.Sender)
	if errors.Is(err, identity.ErrNotFound) {
		return chat.Reply{Text: "Your chat identity is not linked to a Bloomery user yet. " + linkHelp, Failed: true}
	}
	if err != nil {
		s.log.Error("chat: look up identity", "provider", provider, "err", err)
		return chat.Reply{Text: "Bloomery could not look up your identity; try again.", Failed: true}
	}
	decision, verb := engine.DecisionApprove, "Approved"
	if in.Kind == chat.KindReject {
		decision, verb = engine.DecisionReject, "Rejected"
	}
	r := in.Ref
	if _, err := s.DecideVisit(ctx, user, r.RunID, r.NodeKey, r.Visit, decision, in.Comment); err != nil {
		return chat.Reply{Text: decisionError(err), Failed: true}
	}
	s.log.Info("chat decision", "run_id", r.RunID, "node_key", r.NodeKey, "user", user, "decision", decision)
	return chat.Reply{Text: fmt.Sprintf("%s %s (visit %d) as %s.", verb, r.NodeKey, r.Visit, user)}
}

// decisionError tells the sender why a decision was refused without
// leaking internals.
func decisionError(err error) string {
	var ae *resource.AdmissionError
	if errors.As(err, &ae) && len(ae.Problems) > 0 {
		msgs := make([]string, len(ae.Problems))
		for i, p := range ae.Problems {
			msgs[i] = p.Message
		}
		return "Not recorded: " + strings.Join(msgs, "; ") + "."
	}
	if errors.Is(err, resource.ErrNotFound) {
		return "Not recorded: the run no longer exists."
	}
	return "Not recorded: Bloomery could not save the decision; try again."
}
