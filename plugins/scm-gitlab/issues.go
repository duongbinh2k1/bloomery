package scmgitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// GitLab's webhook payloads for issues and comments (ADR 0029, ADR 0056):
// https://docs.gitlab.com/user/project/integrations/webhook_events/

type hookUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type hookLabel struct {
	Title string `json:"title"`
}

func titles(ls []hookLabel) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Title)
	}
	return out
}

// issueHook is the part of an "Issue Hook" payload used here.
type issueHook struct {
	ObjectKind       string   `json:"object_kind"`
	User             hookUser `json:"user"`
	ObjectAttributes struct {
		IID         int    `json:"iid"`
		Title       string `json:"title"`
		Description string `json:"description"`
		URL         string `json:"url"`
		AuthorID    int64  `json:"author_id"`
	} `json:"object_attributes"`
	Labels  []hookLabel `json:"labels"`
	Changes struct {
		Labels *struct {
			Previous []hookLabel `json:"previous"`
			Current  []hookLabel `json:"current"`
		} `json:"labels"`
	} `json:"changes"`
}

// issueHookEvent maps an issue whose labels gained one or more titles to
// an IssueLabeled event. GitLab reports a label change as the label sets
// before and after, so one hook may add several labels; an update that
// only removes labels, or changes no label, is ignored.
func (p *Provider) issueHookEvent(ctx context.Context, body []byte) (scm.InboundEvent, error) {
	var h issueHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm gitlab: decode issue hook: %w", err)
	}
	a := h.ObjectAttributes
	if h.ObjectKind != "issue" || a.IID <= 0 || h.User.Username == "" || h.Changes.Labels == nil {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	before := titles(h.Changes.Labels.Previous)
	var added []string
	for _, l := range titles(h.Changes.Labels.Current) {
		if l != "" && !slices.Contains(before, l) {
			added = append(added, l)
		}
	}
	if len(added) == 0 {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	author, err := p.author(ctx, a.AuthorID, h.User)
	if err != nil {
		return scm.InboundEvent{}, err
	}
	return scm.InboundEvent{Issue: &scm.IssueEvent{Kind: scm.IssueLabeled, Sender: h.User.Username, Number: strconv.Itoa(a.IID),
		Title: a.Title, Body: a.Description, URL: a.URL, Author: author, Labels: titles(h.Labels), AddedLabels: added}}, nil
}

// noteHook is the part of a "Note Hook" payload used here.
type noteHook struct {
	ObjectKind       string   `json:"object_kind"`
	User             hookUser `json:"user"`
	ObjectAttributes struct {
		Note         string `json:"note"`
		NoteableType string `json:"noteable_type"`
		Action       string `json:"action"`
		System       bool   `json:"system"`
		URL          string `json:"url"`
	} `json:"object_attributes"`
	Issue struct {
		IID         int         `json:"iid"`
		Title       string      `json:"title"`
		Description string      `json:"description"`
		AuthorID    int64       `json:"author_id"`
		Labels      []hookLabel `json:"labels"`
	} `json:"issue"`
}

// noteHookEvent maps a new comment on an issue to an IssueCommented event.
// Comments on merge requests, commits and snippets, edited comments and
// system notes ("added ~bug label") are ignored. GitLab versions that send
// no action only send hooks for new comments.
func (p *Provider) noteHookEvent(ctx context.Context, body []byte) (scm.InboundEvent, error) {
	var h noteHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm gitlab: decode note hook: %w", err)
	}
	n, is := h.ObjectAttributes, h.Issue
	if h.ObjectKind != "note" || n.NoteableType != "Issue" || n.System || (n.Action != "create" && n.Action != "") ||
		n.Note == "" || is.IID <= 0 || h.User.Username == "" {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	author, err := p.author(ctx, is.AuthorID, h.User)
	if err != nil {
		return scm.InboundEvent{}, err
	}
	issueURL, _, _ := strings.Cut(n.URL, "#") // the note's URL is the issue's plus #note_<id>
	return scm.InboundEvent{Issue: &scm.IssueEvent{Kind: scm.IssueCommented, Sender: h.User.Username, Number: strconv.Itoa(is.IID),
		Title: is.Title, Body: is.Description, URL: issueURL, Author: author, Labels: titles(is.Labels), Comment: n.Note}}, nil
}

// author returns the username of the issue's author. Payloads name the
// author by id only: when it is not whoever acted, it is looked up. An
// author GitLab no longer knows (a deleted account) is "".
func (p *Provider) author(ctx context.Context, id int64, actor hookUser) (string, error) {
	if id <= 0 {
		return "", nil
	}
	if id == actor.ID {
		return actor.Username, nil
	}
	var u struct {
		Username string `json:"username"`
	}
	err := p.call(ctx, http.MethodGet, "/users/"+strconv.FormatInt(id, 10), nil, nil, &u)
	if isStatus(err, http.StatusNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("scm gitlab: issue author %d: %w", id, err)
	}
	return u.Username, nil
}
