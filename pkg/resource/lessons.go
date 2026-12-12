package resource

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// LessonProposal is a lesson an agent proposes (ADR 0026).
type LessonProposal struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// AppliesTo is project, unit or org, relative to the run's project;
	// empty means project.
	AppliesTo string `json:"appliesTo,omitempty"`
}

// Target returns AppliesTo, project when empty.
func (l LessonProposal) Target() string {
	if l.AppliesTo == "" {
		return LessonProject
	}
	return l.AppliesTo
}

// CheckLessons applies the rules for a task's lessons: at most maxLessons,
// each with a one-line title, a body within bounds, and a target among
// appliesTo. The runner checks them before sending; the server again.
func CheckLessons(ls []LessonProposal, maxLessons int, appliesTo []string) error {
	if len(ls) > maxLessons {
		return fmt.Errorf("%d lessons; the node allows at most %d", len(ls), maxLessons)
	}
	for i, l := range ls {
		title, body := strings.TrimSpace(l.Title), strings.TrimSpace(l.Body)
		switch {
		case title == "" || len(title) > MaxLessonTitle || strings.ContainsAny(title, "\r\n"):
			return fmt.Errorf("lesson %d: the title must be one line of 1 to %d bytes", i+1, MaxLessonTitle)
		case body == "" || len(body) > MaxLessonBody:
			return fmt.Errorf("lesson %d: the body must be 1 to %d bytes", i+1, MaxLessonBody)
		case !utf8.ValidString(title) || !utf8.ValidString(body):
			return fmt.Errorf("lesson %d: not valid UTF-8", i+1)
		case !slices.Contains(appliesTo, l.Target()):
			return fmt.Errorf("lesson %d: appliesTo %q is not allowed by the node (allowed: %v)", i+1, l.Target(), appliesTo)
		}
	}
	return nil
}
