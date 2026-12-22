package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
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

func TestPrintRunSubflow(t *testing.T) {
	outputs, err := structpb.NewStruct(map[string]any{"verdict": "ok"})
	require.NoError(t, err)
	r := &bloomeryv1.Run{Id: "c1", Project: "p", Workflow: "review-flow", Status: "succeeded", ParentRunId: "r1", ParentNodeId: "n1",
		Outputs: outputs, Nodes: []*bloomeryv1.NodeInstance{{Key: "inner", Visit: 1, Type: "subflow", Status: "running", ChildRunId: "c2"}}}
	var b strings.Builder
	require.NoError(t, printRun(&b, r, "table"))
	require.Contains(t, b.String(), "Subflow of run r1\n")
	require.Contains(t, b.String(), `Outputs: {"verdict":"ok"}`)
	require.Contains(t, b.String(), "run c2")
	j := runJSON(r)
	require.Equal(t, "r1", j["parentRunId"])
	require.Equal(t, map[string]any{"verdict": "ok"}, j["outputs"])
	require.Equal(t, "c2", j["nodes"].([]map[string]any)[0]["childRunId"])
}

func TestParseInputs(t *testing.T) {
	declared := map[string]api.InputSpec{"version": {Type: "string"}, "count": {Type: "integer"}, "strict": {Type: "boolean"}}
	got, err := parseInputs([]string{"version=1.4", "count=3", "strict=true", "other=[1]", "text=a=b"}, `{"base": "main", "count": 9}`, declared)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"version": "1.4", "count": 3.0, "strict": true, "other": []any{1.0}, "text": "a=b", "base": "main"}, got)

	_, err = parseInputs([]string{"nope"}, "", nil)
	require.ErrorContains(t, err, `--input "nope": want key=value`)
	_, err = parseInputs(nil, "[", nil)
	require.ErrorContains(t, err, "--inputs-json: ")
}
