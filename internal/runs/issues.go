package runs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/expr"
	"github.com/duongbinh2k1/bloomery/internal/identity"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// commandPrefix starts a Bloomery command in an issue comment (ADR 0029).
const commandPrefix = "/bloomery"

// Identities resolves SCM logins to Bloomery users (ADR 0029).
type Identities interface {
	Redeem(ctx context.Context, provider, sender, code string) (identity.Link, error)
	UserFor(ctx context.Context, provider, login string) (string, error)
}

// WithIssueTriggers lets issue and comment webhooks link identities and
// start runs (ADR 0029). publicURL, when set, is linked from replies.
// Without it, issue events are acknowledged and ignored.
func WithIssueTriggers(ids Identities, publicURL string, log *slog.Logger) Option {
	return func(s *Service) { s.identities, s.publicURL, s.log = ids, publicURL, log }
}

// issueEvent is something a person did on an issue, from an SCM (ADR
// 0029) or an issue tracker (ADR 0039).
type issueEvent struct {
	kind        string // scm.IssueLabeled or scm.IssueCommented
	sender      string
	senderIsBot bool
	// addedLabels are the labels added (labeled); comment is the comment
	// (commented).
	addedLabels []string
	comment     string
	issue       issueFields
}

// issueFields is the issue templates see as `issue`.
type issueFields struct {
	number, title, body, url, author string
	labels                           []string
}

// issueSource is where an issue event came from and how to answer there.
type issueSource struct {
	// provider names the source and the identity links of its senders.
	provider string
	// source is the run source of the runs it starts (ADR 0041).
	source string
	// reply posts a best-effort answer on the issue.
	reply func(ctx context.Context, body string)
	// mention renders a sender in a reply.
	mention func(sender string) string
	// tracked, when set, is recorded with every run the event starts, so
	// the issue follows the run (ADR 0039).
	tracked func(ctx context.Context, q *db.Queries, runID pgtype.UUID) error
}

// issueCommand is a parsed "/bloomery <verb> <arg>" comment.
type issueCommand struct{ verb, arg string }

// parseCommand reads the command on the comment's first line; ok is false
// for comments that are not addressed to Bloomery.
func parseCommand(comment string) (issueCommand, bool) {
	line, _, _ := strings.Cut(strings.TrimSpace(comment), "\n")
	fields := strings.Fields(line)
	if len(fields) == 0 || fields[0] != commandPrefix {
		return issueCommand{}, false
	}
	c := issueCommand{}
	if len(fields) > 1 {
		c.verb = fields[1]
	}
	if len(fields) == 3 {
		c.arg = fields[2]
	} else if len(fields) > 3 {
		c.verb = "" // extra words: show the usage
	}
	return c, true
}

const commandUsage = "Commands: `/bloomery run <workflow>` starts a workflow, `/bloomery link <code>` links your account (get a code with `bloomery identity link %s --login %s`)."

// onIssue handles a verified issue event: a link command, a run command,
// or a label that starts workflows. Problems the sender can fix are
// replied on the issue and are not errors, so the source does not retry;
// it returns the ids of the runs started.
func (s *Service) onIssue(ctx context.Context, src issueSource, project, delivery string, ev issueEvent) ([]string, error) {
	if s.identities == nil || ev.senderIsBot { // bots: our own replies must not loop
		return nil, nil
	}
	var workflows []string
	switch ev.kind {
	case scm.IssueCommented:
		cmd, ok := parseCommand(ev.comment)
		if !ok {
			return nil, nil
		}
		switch {
		case cmd.verb == "link" && cmd.arg != "":
			s.link(ctx, src, ev.sender, cmd.arg)
			return nil, nil
		case cmd.verb == "run" && cmd.arg != "":
			workflows = []string{cmd.arg}
		default:
			src.reply(ctx, fmt.Sprintf(commandUsage, src.provider, ev.sender))
			return nil, nil
		}
	case scm.IssueLabeled:
		triggers, err := s.resources.IssueTriggers(ctx, project)
		if err != nil {
			return nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(triggers)) {
			l := triggers[name].Label
			if l != "" && slices.ContainsFunc(ev.addedLabels, func(a string) bool { return strings.EqualFold(a, l) }) {
				workflows = append(workflows, name)
			}
		}
		if len(workflows) == 0 {
			return nil, nil // a label that triggers nothing
		}
	default:
		return nil, nil
	}
	user, err := s.identities.UserFor(ctx, src.provider, ev.sender)
	if errors.Is(err, identity.ErrNotFound) {
		src.reply(ctx, fmt.Sprintf("%s, your %s account is not linked to a Bloomery user, so nothing was started. Run `bloomery identity link %s --login %s` and post the command it prints.",
			src.mention(ev.sender), src.provider, src.provider, ev.sender))
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var started []string
	for _, wf := range workflows {
		id, err := s.startFromIssue(ctx, src, user, project, delivery, wf, ev)
		if err != nil {
			return started, err
		}
		if id != "" {
			started = append(started, id)
		}
	}
	return started, nil
}

// startFromIssue starts workflow for user, or replies why it did not.
func (s *Service) startFromIssue(ctx context.Context, src issueSource, user, project, delivery, workflow string, ev issueEvent) (string, error) {
	triggers, err := s.resources.IssueTriggers(ctx, project)
	if err != nil {
		return "", err
	}
	tr, ok := triggers[workflow]
	if !ok {
		src.reply(ctx, fmt.Sprintf("Workflow `%s` does not exist in project %s or does not accept issue triggers (spec.triggers.issue).", workflow, project))
		return "", nil
	}
	inputs, err := triggerInputs(tr, ev.issue, ev.sender)
	if err != nil {
		src.reply(ctx, fmt.Sprintf("Workflow `%s` could not read this issue: %v", workflow, err))
		return "", nil
	}
	key := ""
	if delivery != "" {
		key = src.provider + ":" + delivery + ":" + workflow
	}
	runID, err := s.startRun(ctx, user, key, project, workflow, inputs, startHooks{source: src.source, created: src.tracked})
	var rej *resource.AdmissionError
	if errors.As(err, &rej) {
		src.reply(ctx, fmt.Sprintf("Workflow `%s` was not started for %s: %s", workflow, user, rej.Error()))
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id := audit.UUIDString(runID)
	msg := fmt.Sprintf("Started `%s` for %s: run %s.", workflow, user, id)
	if s.publicURL != "" {
		msg = fmt.Sprintf("Started `%s` for %s: [run %s](%s).", workflow, user, id, s.runURL(id))
	}
	src.reply(ctx, msg)
	return id, nil
}

// runURL is the run's page under publicURL ("" without one).
func (s *Service) runURL(id string) string {
	if s.publicURL == "" {
		return ""
	}
	return strings.TrimRight(s.publicURL, "/") + "/runs/" + id
}

// link redeems a link code posted by sender and replies with the outcome.
func (s *Service) link(ctx context.Context, src issueSource, sender, code string) {
	l, err := s.identities.Redeem(ctx, src.provider, sender, code)
	switch {
	case err == nil:
		src.reply(ctx, fmt.Sprintf("%s is now linked to Bloomery user %s.", src.mention(l.Login), l.User))
	case errors.Is(err, identity.ErrBadCode), errors.Is(err, identity.ErrInvalid):
		src.reply(ctx, fmt.Sprintf("%s, that code is not valid for your account: it may have expired or been made for another account.", src.mention(sender)))
	default:
		s.logger().ErrorContext(ctx, "redeem identity link code", "provider", src.provider, "error", err)
	}
}

// triggerInputs renders the trigger's input templates over the issue;
// actor is whoever labeled or commented.
func triggerInputs(tr api.IssueTrigger, is issueFields, actor string) (map[string]any, error) {
	env, err := expr.NewEnv(expr.ContextTrigger)
	if err != nil {
		return nil, err
	}
	labels := make([]any, len(is.labels))
	for i, l := range is.labels {
		labels[i] = l
	}
	vars := expr.Vars{Issue: map[string]any{"number": is.number, "title": is.title, "body": is.body, "url": is.url,
		"author": is.author, "actor": actor, "labels": labels}}
	out := make(map[string]any, len(tr.Inputs))
	for name, src := range tr.Inputs {
		tpl, err := env.ParseTemplate(src)
		if err != nil {
			return nil, fmt.Errorf("input %s: %w", name, err)
		}
		if out[name], err = tpl.Render(vars); err != nil {
			return nil, fmt.Errorf("input %s: %w", name, err)
		}
	}
	return out, nil
}

// scmIssue adapts an SCM issue event (ADR 0029): replies are comments on
// the issue or pull request through the repository's provider.
func (s *Service) scmIssue(provider string, repo api.RepoRef, ev scm.IssueEvent) (issueSource, issueEvent) {
	ref := scm.RepoRef{Provider: repo.Provider, URL: repo.URL}
	src := issueSource{provider: provider, source: api.RunSourceIssue, mention: func(login string) string { return "@" + login },
		reply: func(ctx context.Context, body string) {
			if s.scm == nil {
				return
			}
			p, err := s.scm(ref.Provider)
			if err == nil {
				err = p.CommentIssue(ctx, ref, ev.Number, body)
			}
			if err != nil && !errors.Is(err, scm.ErrNotSupported) {
				s.logger().WarnContext(ctx, "reply on issue", "provider", ref.Provider, "issue", ev.Number, "error", err)
			}
		}}
	var added []string
	if ev.Label != "" {
		added = []string{ev.Label}
	}
	return src, issueEvent{kind: ev.Kind, sender: ev.Sender, senderIsBot: ev.SenderIsBot, addedLabels: added, comment: ev.Comment,
		issue: issueFields{number: ev.Number, title: ev.Title, body: ev.Body, url: ev.URL, author: ev.Author, labels: ev.Labels}}
}

func (s *Service) logger() *slog.Logger {
	if s.log == nil {
		return slog.Default()
	}
	return s.log
}
