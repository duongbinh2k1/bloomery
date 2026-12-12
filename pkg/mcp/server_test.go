package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestToolServer(t *testing.T) {
	s := &ToolServer{Name: "kb", Version: "1", Tools: []Tool{{Name: "echo"}},
		Call: func(_ context.Context, name string, args json.RawMessage) ToolResult {
			return TextResult(name+" "+string(args), false)
		}}
	hs := httptest.NewServer(s)
	defer hs.Close()

	c := &Client{URL: hs.URL}
	tools, err := c.ListTools(t.Context())
	require.NoError(t, err)
	require.Equal(t, []Tool{{Name: "echo"}}, tools)
	res, err := c.CallTool(t.Context(), "echo", map[string]any{"x": 1})
	require.NoError(t, err)
	require.Equal(t, TextResult(`echo {"x":1}`, false), res)
	_, err = c.CallTool(t.Context(), "other", nil)
	require.ErrorContains(t, err, "unknown tool other")

	post := func(body string) (int, string) {
		resp, err := http.Post(hs.URL, "application/json", strings.NewReader(body)) //nolint:noctx // test
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(data)
	}
	code, _ := post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	require.Equal(t, http.StatusAccepted, code)
	code, body := post(`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"resources/list"}]`)
	require.Equal(t, http.StatusOK, code)
	msgs, batch, err := ParseBody([]byte(body))
	require.NoError(t, err)
	require.True(t, batch)
	require.Nil(t, msgs[0].Error)
	require.Equal(t, errMethodNotFound, msgs[1].Error.Code)
	resp, err := http.Get(hs.URL) //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
}
