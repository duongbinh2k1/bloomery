package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// lessonsPath is where an agent writes the lessons it proposes (ADR 0026).
// Never committed; the secret scan always covers it.
const lessonsPath = ".bloomery/lessons.json"

// lessonsSection is the JobSpec's lessons section: present when the node
// allows the agent to propose lessons.
type lessonsSection struct {
	Max       int      `json:"max"`
	AppliesTo []string `json:"appliesTo"`
}

// lessonsNote tells the agent how to propose lessons.
func (l *lessonsSection) note() string {
	if l == nil {
		return ""
	}
	return fmt.Sprintf(" If you learned something future work in this codebase should know (a pitfall, a required order of steps, "+
		"a convention that is not written down), you may propose up to %d lesson(s) as a JSON array in %s: "+
		`[{"title": "one line", "body": "Markdown, at most %d bytes", "appliesTo": one of %q}]. `+
		"People review every lesson before anyone else sees it. Never put secrets or personal data in a lesson.",
		l.Max, lessonsPath, api.MaxLessonBody, l.AppliesTo)
}

// readLessons reads and checks the lessons the agent proposed; none when
// the node does not allow them or the agent wrote none.
func (x *execution) readLessons(ctx context.Context, sb sandbox.Sandbox) ([]*bloomeryv1.LessonProposal, error) {
	l := x.spec.Lessons
	if l == nil {
		return nil, nil
	}
	files, err := sb.GetFiles(ctx, []string{lessonsPath})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fail("lessons_invalid", "read %s: %v", lessonsPath, err)
	}
	var ls []api.LessonProposal
	if err := json.Unmarshal(files[0].Data, &ls); err != nil {
		return nil, fail("lessons_invalid", "%s is not a JSON array of lessons: %v", lessonsPath, err)
	}
	if err := api.CheckLessons(ls, l.Max, l.AppliesTo); err != nil {
		return nil, fail("lessons_invalid", "%s: %v", lessonsPath, err)
	}
	out := make([]*bloomeryv1.LessonProposal, len(ls))
	for i, p := range ls {
		out[i] = &bloomeryv1.LessonProposal{Title: p.Title, Body: p.Body, AppliesTo: p.Target()}
	}
	if len(out) > 0 {
		x.system(ctx, "the agent proposed %d lesson(s) for review", len(out))
	}
	return out, nil
}
