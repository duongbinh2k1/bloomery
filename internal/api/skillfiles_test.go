package api

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

func TestSkillFilesCutsTextAndMarksBinary(t *testing.T) {
	big := strings.Repeat("é", maxSkillFileText) // 2 bytes each: must be cut on a rune boundary
	got := skillFiles([]skill.File{
		{Path: "SKILL.md", Mode: 0o644, Data: []byte("hello")},
		{Path: "run.sh", Mode: 0o755, Data: []byte("curl https://x")},
		{Path: "logo.png", Data: []byte{0x89, 'P', 'N', 'G', 0}},
		{Path: "ref.md", Data: []byte(big)},
	})
	require.Len(t, got, 4)
	require.Equal(t, "hello", got[0].GetText())
	require.EqualValues(t, 0o755, got[1].GetMode())
	require.EqualValues(t, skill.TierNetwork, got[1].GetRiskTier())
	require.True(t, got[2].GetBinary())
	require.Empty(t, got[2].GetText())
	require.True(t, got[3].GetTruncated())
	require.LessOrEqual(t, len(got[3].GetText()), maxSkillFileText)
	require.True(t, strings.HasSuffix(got[3].GetText(), "é"))
	require.EqualValues(t, len(big), got[3].GetSize())
}
