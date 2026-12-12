package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
)

// Transition implements tracker.Provider (ADR 0064). Jira workflows name
// their transitions differently and give them per-workflow ids, so the
// target is a status: the issue takes the first transition, in the order
// Jira lists them, whose destination has that name.
func (p *Provider) Transition(ctx context.Context, issue tracker.IssueRef, status string) error {
	status = strings.TrimSpace(status)
	if status == "" {
		return errors.New("jira: a transition needs a status")
	}
	base, err := issuePath(issue.Key)
	if err != nil {
		return err
	}
	path := base + "/transitions"
	var cur struct {
		Fields struct {
			Status struct {
				Name string `json:"name"`
			} `json:"status"`
		} `json:"fields"`
	}
	if err := p.call(ctx, http.MethodGet, base+"?fields=status", nil, &cur); err != nil {
		return err
	}
	from := cur.Fields.Status.Name
	if strings.EqualFold(from, status) {
		return nil
	}
	// Jira lists only the transitions the token's account may take from
	// the current status.
	var list struct {
		Transitions []struct {
			ID string `json:"id"`
			To struct {
				Name string `json:"name"`
			} `json:"to"`
		} `json:"transitions"`
	}
	if err := p.call(ctx, http.MethodGet, path, nil, &list); err != nil {
		return err
	}
	for _, t := range list.Transitions {
		if !strings.EqualFold(t.To.Name, status) {
			continue
		}
		err := p.call(ctx, http.MethodPost, path, map[string]any{"transition": map[string]string{"id": t.ID}}, nil)
		var api *apiError
		if errors.As(err, &api) && api.status == http.StatusBadRequest {
			// A transition screen with required fields, or a validator.
			return fmt.Errorf("%w: %s from %q to %q: %w", tracker.ErrNoTransition, issue.Key, from, status, err)
		}
		return err
	}
	return fmt.Errorf("%w: %s cannot move from %q to %q", tracker.ErrNoTransition, issue.Key, from, status)
}
