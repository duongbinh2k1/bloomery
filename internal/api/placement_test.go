package api

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
)

func TestToPlacement(t *testing.T) {
	require.Nil(t, toPlacement(engine.TaskKindAction, "default", nil), "the server runs action tasks")
	p := toPlacement(engine.TaskKindAgent, "eu", []string{"gpu"})
	require.Equal(t, "eu", p.GetPool())
	require.Equal(t, []string{"gpu"}, p.GetLabels())
}
