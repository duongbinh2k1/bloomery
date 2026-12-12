package runner

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// shipper returns a log shipper whose loop has already stopped, so only
// the test's own flushes send anything.
func shipper(t *testing.T, r redactor) (*logShipper, *fakeLogs) {
	t.Helper()
	fl := &fakeLogs{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := newLogShipper(ctx, fl, "t", "l", slog.New(slog.DiscardHandler), r)
	s.wait()
	return s, fl
}

func TestLogsRedactSecretSplitAcrossWrites(t *testing.T) {
	s, fl := shipper(t, sharedScanner(t))
	tok := fakeGitHubToken()
	w := s.stream("stdout")
	_, _ = w.Write([]byte("export GITHUB_TOKEN=" + tok[:10]))
	s.flush(t.Context(), false) // the unfinished line is held, not sent
	require.Empty(t, fl.text("stdout"))
	_, _ = w.Write([]byte(tok[10:] + "\nbuild ok\n"))
	s.flush(t.Context(), false)
	got := fl.text("stdout")
	require.NotContains(t, got, tok)
	require.NotContains(t, got, tok[10:])
	require.Contains(t, got, "export GITHUB_TOKEN="+redactedMark+"\n")
	require.Contains(t, got, "build ok\n")
}

func TestLogsPartialLineSentAfterTwoFlushes(t *testing.T) {
	s, fl := shipper(t, nil)
	_, _ = s.stream("stderr").Write([]byte("downloading 42%"))
	s.flush(t.Context(), false)
	require.Empty(t, fl.text("stderr"))
	s.flush(t.Context(), false)
	require.Equal(t, "downloading 42%", fl.text("stderr"))
}

func TestLogsLongLineGoesOutInPieces(t *testing.T) {
	s, fl := shipper(t, nil)
	long := strings.Repeat("x", logChunkBytes+10)
	_, _ = s.stream("stdout").Write([]byte(long))
	s.flush(t.Context(), false)
	require.Equal(t, long, fl.text("stdout"), "a line longer than a chunk is not held")
}

type failingRedactor struct{}

func (failingRedactor) secretsIn(context.Context, []string) ([]string, error) {
	return nil, errors.New("boom")
}

func TestLogsWithheldWhenRedactionFails(t *testing.T) {
	s, fl := shipper(t, failingRedactor{})
	_, _ = s.stream("stdout").Write([]byte("password=hunter2hunter2\n"))
	s.flush(t.Context(), true)
	require.Equal(t, withheldMark+"\n", fl.text("stdout"))
}

type fixedRedactor []string

func (f fixedRedactor) secretsIn(context.Context, []string) ([]string, error) { return f, nil }

func TestRedactTextsLongestFirst(t *testing.T) {
	out, err := redactTexts(t.Context(), fixedRedactor{"abcd1234", "xxabcd1234yy"}, []string{"k=xxabcd1234yy and abcd1234"})
	require.NoError(t, err)
	require.Equal(t, []string{"k=" + redactedMark + " and " + redactedMark}, out)
}

func TestRedactedReport(t *testing.T) {
	tok := fakeGitHubToken()
	x, _, _ := newExec(t, jobSpec{TaskID: "t1"})
	x.r.scanner = sharedScanner(t)
	x.report = &verifyReport{Result: "failed", Checks: []checkResult{
		{Name: "test", Status: "failed", Output: "FAIL: token " + tok + " rejected\n"},
		{Name: "build", Status: "passed"},
	}}
	rep := x.redactedReport(t.Context())
	require.NotContains(t, rep.Checks[0].Output, tok)
	require.Contains(t, rep.Checks[0].Output, redactedMark)
	require.Contains(t, x.report.Checks[0].Output, tok, "the in-memory report is not changed")
}
