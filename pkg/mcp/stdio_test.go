package mcp_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/mcp/mcptest"
)

func post(t *testing.T, c *http.Client, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://stdio.invalid/", strings.NewReader(body))
	require.NoError(t, err)
	resp, err := c.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

// A stdio server answers through the transport like an http server: ids
// are the caller's, log lines and server-sent requests do not confuse it,
// notifications get 202, and concurrent sessions with equal ids do not mix.
func TestStdioTransport(t *testing.T) {
	srv := mcptest.NewStdio(mcp.Tool{Name: "search", Description: "find", InputSchema: json.RawMessage(`{"type":"object"}`)})
	tr := mcp.NewStdioTransport(srv.Stdio())
	t.Cleanup(func() { _ = tr.Close() })
	c := &http.Client{Transport: tr}

	tools, err := (&mcp.Client{URL: "http://stdio.invalid/", HTTP: c}).ListTools(t.Context())
	require.NoError(t, err)
	require.Len(t, tools, 1)
	require.Equal(t, "search", tools[0].Name)

	status, _ := post(t, c, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	require.Equal(t, http.StatusAccepted, status)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, body := post(t, c, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"search","arguments":{}}}`)
			require.Equal(t, http.StatusOK, status, i)
			var m mcp.Message
			require.NoError(t, json.Unmarshal(body, &m))
			require.JSONEq(t, `7`, string(m.ID), "the caller's id comes back")
			require.Contains(t, string(m.Result), "ok search")
		}()
	}
	wg.Wait()

	status, body := post(t, c, `[{"jsonrpc":"2.0","id":"a","method":"tools/list"},{"jsonrpc":"2.0","id":"b","method":"ping"}]`)
	require.Equal(t, http.StatusOK, status)
	var batch []mcp.Message
	require.NoError(t, json.Unmarshal(body, &batch))
	require.Len(t, batch, 2)
	require.JSONEq(t, `"a"`, string(batch[0].ID))
	require.JSONEq(t, `"b"`, string(batch[1].ID))

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://stdio.invalid/", nil)
	require.NoError(t, err)
	get, err := c.Do(req)
	require.NoError(t, err)
	_ = get.Body.Close()
	require.Equal(t, http.StatusMethodNotAllowed, get.StatusCode)

	require.Eventually(t, func() bool { return slices.Contains(srv.Calls(), "answered roots/list") }, 5*time.Second, 10*time.Millisecond,
		"a request from the server is answered (method not found)")

	require.NoError(t, tr.Close())
	<-tr.Done()
	req, err = http.NewRequestWithContext(t.Context(), http.MethodPost, "http://stdio.invalid/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	require.NoError(t, err)
	if after, err2 := c.Do(req); err2 == nil {
		_ = after.Body.Close()
		t.Fatal("a stopped server still answered")
	} else {
		err = err2
	}
	require.Error(t, err, "a stopped server fails requests")
}
