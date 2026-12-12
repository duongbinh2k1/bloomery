package resource

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSourcePack(t *testing.T) {
	for source, want := range map[string]string{
		SourceProject:                  "",
		"":                             "",
		packSource("starter", "1.0.0"): "starter",
		"pack/odd":                     "odd",
	} {
		require.Equal(t, want, SourcePack(source), source)
	}
}
