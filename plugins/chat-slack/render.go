package slack

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// Action ids of the message buttons.
const (
	actionApprove = "bloomery.approve"
	actionReject  = "bloomery.reject"
	actionOpen    = "bloomery.open"
)

// maxComment bounds a decision comment shown in a message.
const maxComment = 300

// escape makes user text safe in mrkdwn: no links, mentions or
// @channel broadcasts can be injected.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// mention formats a member id; ids are stored lowercase by identity links
// (ADR 0029) and Slack's are uppercase.
func mention(id string) string { return "<@" + strings.ToUpper(id) + ">" }

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// fallback is the notification text shown where blocks are not.
func fallback(a chat.Approval) string {
	return fmt.Sprintf("%s: %s in %s/%s", headline(a.State), a.Title, a.Project, a.Workflow)
}

func headline(state string) string {
	switch state {
	case chat.StateApproved:
		return "Approved"
	case chat.StateRejected:
		return "Rejected"
	case chat.StateClosed:
		return "No longer waiting"
	default:
		return "Approval needed"
	}
}

func icon(decision string) string {
	if decision == "reject" {
		return ":x:"
	}
	return ":white_check_mark:"
}

func text(kind, s string) map[string]any { return map[string]any{"type": kind, "text": s} }

// approvalBlocks renders an approval request.
func approvalBlocks(a chat.Approval) ([]map[string]any, error) {
	value, err := json.Marshal(a.Ref)
	if err != nil {
		return nil, fmt.Errorf("chat slack: encode approval ref: %w", err)
	}
	summary := fmt.Sprintf("*%s*: *%s* in `%s/%s`\nRun `%s` started by %s", headline(a.State), escape(a.Title),
		escape(a.Project), escape(a.Workflow), shortID(a.Ref.RunID), escape(a.TriggeredBy))
	blocks := []map[string]any{{"type": "section", "text": text("mrkdwn", summary)}}

	var who []string
	if a.Role != "" {
		who = append(who, fmt.Sprintf("%d of %d approvals from *%s*", a.Approved, a.Needed, escape(a.Role)))
	}
	if a.State == chat.StateWaiting && len(a.Mentions) > 0 {
		ms := make([]string, len(a.Mentions))
		for i, m := range a.Mentions {
			ms[i] = mention(m)
		}
		who = append(who, strings.Join(ms, " "))
	}
	if len(who) > 0 {
		blocks = append(blocks, map[string]any{"type": "context", "elements": []any{text("mrkdwn", strings.Join(who, " · "))}})
	}
	if len(a.Decisions) > 0 {
		lines := make([]string, len(a.Decisions))
		for i, d := range a.Decisions {
			lines[i] = fmt.Sprintf("%s %s", icon(d.Decision), escape(d.User))
			if c := strings.TrimSpace(d.Comment); c != "" {
				lines[i] += ": " + escape(clip(strings.ReplaceAll(c, "\n", " "), maxComment))
			}
		}
		blocks = append(blocks, map[string]any{"type": "section", "text": text("mrkdwn", strings.Join(lines, "\n"))})
	}

	var buttons []any
	if a.State == chat.StateWaiting && !a.FormOnly {
		buttons = append(buttons,
			map[string]any{"type": "button", "action_id": actionApprove, "style": "primary", "value": string(value), "text": text("plain_text", "Approve")},
			map[string]any{"type": "button", "action_id": actionReject, "style": "danger", "value": string(value), "text": text("plain_text", "Reject")})
	}
	if a.State == chat.StateWaiting && a.FormOnly {
		blocks = append(blocks, map[string]any{"type": "context", "elements": []any{text("mrkdwn", "This approval has a form: open the run to fill it in.")}})
	}
	if a.URL != "" {
		buttons = append(buttons, map[string]any{"type": "button", "action_id": actionOpen, "url": a.URL, "text": text("plain_text", "Open run")})
	}
	if len(buttons) > 0 {
		blocks = append(blocks, map[string]any{"type": "actions", "block_id": "bloomery", "elements": buttons})
	}
	return blocks, nil
}

// Rejection modal identifiers.
const (
	rejectCallback = "bloomery.reject"
	commentBlock   = "comment"
	commentAction  = "comment"
)

// rejectModal asks for the comment a rejection needs.
func rejectModal(m modalMeta) (map[string]any, error) {
	ref := m.Ref
	meta, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("chat slack: encode approval ref: %w", err)
	}
	return map[string]any{
		"type": "modal", "callback_id": rejectCallback, "private_metadata": string(meta),
		"title":  text("plain_text", "Reject"),
		"submit": text("plain_text", "Reject"),
		"close":  text("plain_text", "Cancel"),
		"blocks": []any{
			map[string]any{"type": "section", "text": text("mrkdwn", fmt.Sprintf("Rejecting *%s* (visit %d) of run `%s`. The run goes back with your comment as feedback.",
				escape(ref.NodeKey), ref.Visit, shortID(ref.RunID)))},
			map[string]any{"type": "input", "block_id": commentBlock, "label": text("plain_text", "Why?"),
				"element": map[string]any{"type": "plain_text_input", "action_id": commentAction, "multiline": true, "max_length": 4000}},
		},
	}, nil
}
