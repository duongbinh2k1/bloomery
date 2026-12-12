package resource

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckLessons(t *testing.T) {
	ok := LessonProposal{Title: "Run migrations before seeding", Body: "The seed job assumes the latest schema."}
	project := []string{LessonProject}
	require.NoError(t, CheckLessons(nil, 3, project))
	require.NoError(t, CheckLessons([]LessonProposal{ok}, 1, project))
	require.Equal(t, LessonProject, ok.Target(), "empty means project")

	for _, c := range []struct {
		name    string
		ls      []LessonProposal
		allowed []string
		want    string
	}{
		{"too many", []LessonProposal{ok, ok}, project, "2 lessons; the node allows at most 1"},
		{"no title", []LessonProposal{{Title: " ", Body: "b"}}, project, "lesson 1: the title must be one line"},
		{"two-line title", []LessonProposal{{Title: "a\nb", Body: "b"}}, project, "the title must be one line"},
		{"long title", []LessonProposal{{Title: strings.Repeat("t", MaxLessonTitle+1), Body: "b"}}, project, "the title"},
		{"no body", []LessonProposal{{Title: "t"}}, project, "the body must be 1 to 4000 bytes"},
		{"long body", []LessonProposal{{Title: "t", Body: strings.Repeat("b", MaxLessonBody+1)}}, project, "the body"},
		{"invalid UTF-8", []LessonProposal{{Title: "t", Body: "\xff"}}, project, "not valid UTF-8"},
		{"target not allowed", []LessonProposal{{Title: "t", Body: "b", AppliesTo: LessonOrg}}, []string{LessonProject, LessonUnit},
			`appliesTo "org" is not allowed by the node (allowed: [project unit])`},
	} {
		t.Run(c.name, func(t *testing.T) {
			require.ErrorContains(t, CheckLessons(c.ls, 1, c.allowed), c.want)
		})
	}
}
