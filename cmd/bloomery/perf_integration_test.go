//go:build integration

package main

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	bloomeryrunner "github.com/duongbinh2k1/bloomery/runner"
)

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

func pct(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := slices.Clone(d)
	slices.Sort(s)
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

// TestPerfConcurrentTasks is the M9 performance evaluation (docs/perf.md):
// N runs of a one-agent-task workflow (mock harness, process sandbox,
// local git) started at once against one PostgreSQL, with enough runner
// slots for all of them. Run with: make perf
func TestPerfConcurrentTasks(t *testing.T) {
	if os.Getenv("BLOOMERY_PERF") == "" {
		t.Skip("set BLOOMERY_PERF=1 (make perf)")
	}
	n := envInt("BLOOMERY_PERF_RUNS", 200)
	runners := envInt("BLOOMERY_PERF_RUNNERS", 4)
	capacity := (n + runners - 1) / runners

	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, greetMock)
	r.must("admin", "apply", "-f", e2eResources(t, bare))
	for i := range runners {
		tok := strings.Fields(r.must("admin", "runner-token", "create"))[0]
		startRunner(t, server, t.TempDir()+fmt.Sprint(i), tok, func(c *bloomeryrunner.Config) { c.Capacity = capacity })
	}
	alice, err := authn.TokenFor(users, "alice")
	require.NoError(t, err)
	c := clientsFor(server, alice)

	start := time.Now()
	ids := make([]string, n)
	var wg sync.WaitGroup
	errs := make(chan error, n)
	// 32 callers at a time: opening n TCP connections at once overflows a
	// default listen backlog (macOS somaxconn is 128), which says nothing
	// about the server.
	sem := make(chan struct{}, 32)
	for i := range n {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			req := connect.NewRequest(&bloomeryv1.StartRunRequest{Project: "code", Workflow: "build"})
			req.Header().Set("Idempotency-Key", fmt.Sprintf("perf-%d-%d", start.UnixNano(), i))
			res, err := c.runs.StartRun(t.Context(), req)
			if err != nil {
				errs <- err
				return
			}
			ids[i] = res.Msg.GetRun().GetId()
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	startedAll := time.Since(start)

	deadline := time.Now().Add(15 * time.Minute)
	var runs []*bloomeryv1.Run
	for {
		runs = runs[:0]
		pending := 0
		token := ""
		for {
			res, err := c.runs.ListRuns(t.Context(), connect.NewRequest(&bloomeryv1.ListRunsRequest{Project: "code", PageSize: 500, PageToken: token}))
			require.NoError(t, err)
			for _, run := range res.Msg.GetRuns() {
				runs = append(runs, run)
				if run.GetStatus() != "succeeded" && run.GetStatus() != "failed" {
					pending++
				}
			}
			if token = res.Msg.GetNextPageToken(); token == "" {
				break
			}
		}
		if pending == 0 && len(runs) >= n {
			break
		}
		require.True(t, time.Now().Before(deadline), "%d runs still pending", pending)
		time.Sleep(200 * time.Millisecond)
	}
	total := time.Since(start)

	var runLat []time.Duration
	queue, taskDur := map[string][]time.Duration{}, map[string][]time.Duration{}
	failed := 0
	for _, run := range runs {
		if run.GetStatus() != "succeeded" {
			failed++
			continue
		}
		runLat = append(runLat, run.GetFinishedAt().AsTime().Sub(run.GetCreatedAt().AsTime()))
		tl, err := c.runs.ListTasks(t.Context(), connect.NewRequest(&bloomeryv1.ListTasksRequest{RunId: run.GetId()}))
		require.NoError(t, err)
		for _, task := range tl.Msg.GetTasks() {
			if task.GetStartedAt() == nil || task.GetFinishedAt() == nil {
				continue
			}
			k := task.GetKind()
			queue[k] = append(queue[k], task.GetStartedAt().AsTime().Sub(task.GetCreatedAt().AsTime()))
			taskDur[k] = append(taskDur[k], task.GetFinishedAt().AsTime().Sub(task.GetStartedAt().AsTime()))
		}
	}
	require.Zero(t, failed, "every run succeeds")
	row := func(name string, d []time.Duration) string {
		return fmt.Sprintf("| %s | %d | %s | %s | %s | %s |", name, len(d), pct(d, 0.5).Round(time.Millisecond),
			pct(d, 0.95).Round(time.Millisecond), pct(d, 0.99).Round(time.Millisecond), pct(d, 1).Round(time.Millisecond))
	}
	report := []string{
		fmt.Sprintf("runs=%d runners=%d×%d go=%s %s/%s cpus=%d", n, runners, capacity, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU()),
		fmt.Sprintf("all StartRun calls returned after %s; all runs finished after %s (%.1f runs/s)",
			startedAll.Round(time.Millisecond), total.Round(time.Millisecond), float64(n)/total.Seconds()),
		"| measure | n | p50 | p95 | p99 | max |", "|---|---|---|---|---|---|",
		row("run: created → succeeded", runLat),
	}
	kinds := make([]string, 0, len(queue))
	for k := range queue {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	for _, k := range kinds {
		report = append(report, row(k+" task: created → started (queue)", queue[k]), row(k+" task: started → finished", taskDur[k]))
	}
	t.Log("\n" + strings.Join(report, "\n"))
	if out := os.Getenv("BLOOMERY_PERF_OUT"); out != "" {
		require.NoError(t, os.WriteFile(out, []byte(strings.Join(report, "\n")+"\n"), 0o600))
	}
}
