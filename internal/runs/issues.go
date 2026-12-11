package runs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/expr"
	"github.com/duongbinh2k1/bloomery/internal/identity"
	"github.com/duongbinh2k1/bloomery/internal/resource"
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

const commandUsage = "Commands: `/bloomery run <workflow>` starts a workflow, `/bloomery link <code>` links your login (get a code with `bloomery identity link`)."

// onIssue handles a verified issue event: a link command, a run command,
// or a label that starts workflows. Problems the sender can fix are
// replied on the issue and are not errors, so the provider does not
// retry; it returns the ids of the runs started.
func (s *Service) onIssue(ctx context.Context, provider, project string, repo api.RepoRef, delivery string, ev scm.IssueEvent) ([]string, error) {
	if s.identities == nil || ev.SenderIsBot { // bots: our own replies must not loop
		return nil, nil
	}
	r := replier{s: s, repo: scm.RepoRef{Provider: repo.Provider, URL: repo.URL}, number: ev.Number}
	var workflows []string
	switch ev.Kind {
	case scm.IssueCommented:
		cmd, ok := parseCommand(ev.Comment)
		if !ok {
			return nil, nil
		}
		switch {
		case cmd.verb == "link" && cmd.arg != "":
			s.link(ctx, r, provider, ev.Sender, cmd.arg)
			return nil, nil
		case cmd.verb == "run" && cmd.arg != "":
			workflows = []string{cmd.arg}
		default:
			r.reply(ctx, commandUsage)
			return nil, nil
		}
	case scm.IssueLabeled:
		triggers, err := s.resources.IssueTriggers(ctx, project)
		if err != nil {
			return nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(triggers)) {
			if l := triggers[name].Label; l != "" && strings.EqualFold(l, ev.Label) {
				workflows = append(workflows, name)
			}
		}
		if len(workflows) == 0 {
			return nil, nil // a label that triggers nothing
		}
	default:
		return nil, nil
	}
	user, err := s.identities.UserFor(ctx, provider, ev.Sender)
	if errors.Is(err, identity.ErrNotFound) {
		r.reply(ctx, fmt.Sprintf("@%s, your %s login is not linked to a Bloomery user, so nothing was started. Run `bloomery identity link %s --login %s` and post the command it prints.",
			ev.Sender, provider, provider, ev.Sender))
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var started []string
	for _, wf := range workflows {
		id, err := s.startFromIssue(ctx, r, user, provider, project, delivery, wf, ev)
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
func (s *Service) startFromIssue(ctx context.Context, r replier, user, provider, project, delivery, workflow string, ev scm.IssueEvent) (string, error) {
	triggers, err := s.resources.IssueTriggers(ctx, project)
	if err != nil {
		return "", err
	}
	tr, ok := triggers[workflow]
	if !ok {
		r.reply(ctx, fmt.Sprintf("Workflow `%s` does not exist in project %s or does not accept issue triggers (spec.triggers.issue).", workflow, project))
		return "", nil
	}
	inputs, err := triggerInputs(tr, ev)
	if err != nil {
		r.reply(ctx, fmt.Sprintf("Workflow `%s` could not read this issue: %v", workflow, err))
		return "", nil
	}
	key := ""
	if delivery != "" {
		key = provider + ":" + delivery + ":" + workflow
	}
	v, err := s.StartRun(ctx, user, key, project, workflow, inputs)
	var rej *resource.AdmissionError
	if errors.As(err, &rej) {
		r.reply(ctx, fmt.Sprintf("Workflow `%s` was not started for %s: %s", workflow, user, rej.Error()))
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id := audit.UUIDString(v.Row.ID)
	msg := fmt.Sprintf("Started `%s` for %s: run %s.", workflow, user, id)
	if s.publicURL != "" {
		msg = fmt.Sprintf("Started `%s` for %s: [run %s](%s/runs/%s).", workflow, user, id, s.publicURL, id)
	}
	r.reply(ctx, msg)
	return id, nil
}

// link redeems a link code posted by sender and replies with the outcome.
func (s *Service) link(ctx context.Context, r replier, provider, sender, code string) {
	l, err := s.identities.Redeem(ctx, provider, sender, code)
	switch {
	case err == nil:
		r.reply(ctx, fmt.Sprintf("@%s is now linked to Bloomery user %s.", l.Login, l.User))
	case errors.Is(err, identity.ErrBadCode), errors.Is(err, identity.ErrInvalid):
		r.reply(ctx, fmt.Sprintf("@%s, that code is not valid for your login: it may have expired or been made for another login.", sender))
	default:
		s.logger().ErrorContext(ctx, "redeem identity link code", "provider", provider, "error", err)
	}
}

// triggerInputs renders the trigger's input templates over the issue.
func triggerInputs(tr api.IssueTrigger, ev scm.IssueEvent) (map[string]any, error) {
	env, err := expr.NewEnv(expr.ContextTrigger)
	if err != nil {
		return nil, err
	}
	labels := make([]any, len(ev.Labels))
	for i, l := range ev.Labels {
		labels[i] = l
	}
	vars := expr.Vars{Issue: map[string]any{"number": ev.Number, "title": ev.Title, "body": ev.Body, "url": ev.URL,
		"author": ev.Author, "actor": ev.Sender, "labels": labels}}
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

// replier posts best-effort replies on one issue (ADR 0029): a failed
// reply is logged, never retried, and changes no state.
type replier struct {
	s      *Service
	repo   scm.RepoRef
	number string
}

func (r replier) reply(ctx context.Context, body string) {
	if r.s.scm == nil {
		return
	}
	p, err := r.s.scm(r.repo.Provider)
	if err == nil {
		err = p.CommentIssue(ctx, r.repo, r.number, body)
	}
	if err != nil && !errors.Is(err, scm.ErrNotSupported) {
		r.s.logger().WarnContext(ctx, "reply on issue", "provider", r.repo.Provider, "issue", r.number, "error", err)
	}
}

func (s *Service) logger() *slog.Logger {
	if s.log == nil {
		return slog.Default()
	}
	return s.log
}
