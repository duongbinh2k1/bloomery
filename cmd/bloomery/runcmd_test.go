package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func TestWaitingFor(t *testing.T) {
	require.Equal(t, "waiting for a runner in pool default", waitingFor(&bloomeryv1.RunnerPlacement{Pool: "default"}))
	require.Equal(t, "waiting for a runner in pool eu with labels gpu, linux",
		waitingFor(&bloomeryv1.RunnerPlacement{Pool: "eu", Labels: []string{"gpu", "linux"}}))
}

func TestPrintWhoAmI(t *testing.T) {
	var b strings.Builder
	printWhoAmI(&b, &bloomeryv1.WhoAmIResponse{User: "ana", Method: "apiToken", Groups: []string{"/dev", "/platform"}})
	require.Equal(t, "user:      ana\nmethod:    apiToken\norg-admin: false\ngroups:    /dev, /platform\n", b.String())
	b.Reset()
	printWhoAmI(&b, &bloomeryv1.WhoAmIResponse{User: "bo", Method: "static", OrgAdmin: true})
	require.Contains(t, b.String(), "groups:    -\n")
}
