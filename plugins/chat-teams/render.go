package teams

import (
	"fmt"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// Verbs of the card's Action.Execute buttons.
const (
	verbApprove = "bloomery.approve"
	verbReject  = "bloomery.reject"
)

// Ids of the comment inputs; their values come back merged into the
// action's data.
const (
	inputApproveComment = "approveComment"
	inputRejectComment  = "rejectComment"
)

// Card limits.
const (
	cardVersion = "1.5"
	cardType    = "application/vnd.microsoft.card.adaptive"
	maxComment  = 300
	maxInput    = 4000
)

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// plain makes user text one line without mention markup. It is shown in
// TextRuns, which Adaptive Cards render without Markdown, so no link can
// be injected either.
func plain(s string) string {
	s = atTag.ReplaceAllString(s, "")
	s = strings.NewReplacer("<at>", "", "</at>", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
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

// summary is the notification text shown where the card is not.
func summary(a chat.Approval) string {
	return fmt.Sprintf("%s: %s in %s/%s", headline(a.State), plain(a.Title), plain(a.Project), plain(a.Workflow))
}

// run is a TextRun; strong runs are bold.
func run(text string, strong bool) map[string]any {
	r := map[string]any{"type": "TextRun", "text": text}
	if strong {
		r["weight"] = "Bolder"
	}
	return r
}

func rich(runs ...map[string]any) map[string]any {
	inl := make([]any, len(runs))
	for i, r := range runs {
		inl[i] = r
	}
	return map[string]any{"type": "RichTextBlock", "inlines": inl}
}

// cardActivity is the message activity carrying the approval's card.
// Text and card are not sent together: Teams would split them into two
// activities.
func cardActivity(a chat.Approval) map[string]any {
	return map[string]any{"type": activityMessage, "summary": summary(a),
		"attachments": []any{map[string]any{"contentType": cardType, "content": approvalCard(a)}}}
}

// approvalCard renders an approval request.
func approvalCard(a chat.Approval) map[string]any {
	body := []any{
		rich(run(headline(a.State)+": ", true), run(plain(a.Title), true),
			run(fmt.Sprintf(" in %s/%s", plain(a.Project), plain(a.Workflow)), false)),
		rich(run(fmt.Sprintf("Run %s started by %s", shortID(a.Ref.RunID), plain(a.TriggeredBy)), false)),
	}
	if a.Role != "" {
		body = append(body, rich(run(fmt.Sprintf("%d of %d approvals from %s", a.Approved, a.Needed, plain(a.Role)), false)))
	}
	var entities []any
	if a.State == chat.StateWaiting && len(a.Mentions) > 0 {
		tags := make([]string, len(a.Mentions))
		for i, id := range a.Mentions {
			// Only the id is known; Teams notifies the person by it.
			name := "approver"
			if len(a.Mentions) > 1 {
				name = fmt.Sprintf("approver %d", i+1)
			}
			tags[i] = "<at>" + name + "</at>"
			entities = append(entities, map[string]any{"type": "mention", "text": tags[i],
				"mentioned": map[string]string{"id": id, "name": name}})
		}
		body = append(body, map[string]any{"type": "TextBlock", "wrap": true, "text": strings.Join(tags, " ")})
	}
	for _, d := range a.Decisions {
		mark := "✅ "
		if d.Decision == "reject" {
			mark = "❌ "
		}
		line := mark + plain(d.User)
		if c := plain(d.Comment); c != "" {
			line += ": " + clip(c, maxComment)
		}
		body = append(body, rich(run(line, false)))
	}
	if a.State == chat.StateWaiting && a.FormOnly {
		body = append(body, rich(run("This approval has a form: open the run to fill it in.", false)))
	}

	var actions []any
	if a.State == chat.StateWaiting && !a.FormOnly {
		data := map[string]any{"ref": a.Ref}
		approve := execute("Approve", verbApprove, "positive", data)
		if a.CommentRequired {
			// Approving needs a comment (ADR 0059): the button opens a
			// form whose comment is required.
			approve = showCard("Approve", commentInput(inputApproveComment, "What did you check?"), execute("Approve", verbApprove, "positive", data))
		}
		actions = append(actions, approve,
			showCard("Reject", commentInput(inputRejectComment, "Why? The run goes back with your comment as feedback."),
				execute("Reject", verbReject, "destructive", data)))
	}
	if a.URL != "" {
		actions = append(actions, map[string]any{"type": "Action.OpenUrl", "title": "Open run", "url": a.URL})
	}
	teams := map[string]any{"width": "Full"}
	if len(entities) > 0 {
		teams["entities"] = entities
	}
	card := map[string]any{"type": "AdaptiveCard", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
		"version": cardVersion, "body": body, "msteams": teams}
	if len(actions) > 0 {
		card["actions"] = actions
	}
	return card
}

func execute(title, verb, style string, data map[string]any) map[string]any {
	return map[string]any{"type": "Action.Execute", "title": title, "verb": verb, "style": style,
		"data": data, "associatedInputs": "auto"}
}

func showCard(title string, input, submit map[string]any) map[string]any {
	return map[string]any{"type": "Action.ShowCard", "title": title, "card": map[string]any{
		"type": "AdaptiveCard", "body": []any{input}, "actions": []any{submit}}}
}

func commentInput(id, label string) map[string]any {
	return map[string]any{"type": "Input.Text", "id": id, "label": label, "isMultiline": true,
		"isRequired": true, "errorMessage": "A comment is required.", "maxLength": maxInput}
}
