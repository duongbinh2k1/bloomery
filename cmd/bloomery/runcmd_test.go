package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func TestWaitingFor(t *testing.T) {
	require.Equal(t, "waiting for a runner in pool default", waitingFor(&bloomeryv1.RunnerPlacement{Pool: "default"}))
	require.Equal(t, "waiting for a runner in pool eu with labels gpu, linux",
		waitingFor(&bloomeryv1.RunnerPlacement{Pool: "eu", Labels: []string{"gpu", "linux"}}))
}
