//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

// chaosServerEnv makes the test binary run only a server with the JSON
// chaosServer config it holds, so the chaos test can SIGKILL it.
const chaosServerEnv = "BLOOMERY_CHAOS_SERVER"

type chaosServer struct {
	Listen, DatabaseURL, UsersFile, Artifacts, Key string
}

func TestMain(m *testing.M) {
	if raw := os.Getenv(chaosServerEnv); raw != "" {
		os.Exit(serveChaos(raw))
	}
	os.Exit(m.Run())
}

func serveChaos(raw string) int {
	var c chaosServer
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	users, _, err := authn.EnsureDevUsers(c.UsersFile, authn.DevUserIDs)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	err = runServer(context.Background(), serveConfig{Listen: c.Listen, DatabaseURL: c.DatabaseURL, Users: users,
		ArtifactStore: server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": c.Artifacts}},
		Signer:        server.DefaultSigner(c.Key), RunnerLease: 3 * time.Second,
		Events: server.EventsConfig{PollInterval: 50 * time.Millisecond}}, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// chaosOutcome is what must not depend on server crashes.
type chaosOutcome struct {
	Status   string
	Nodes    []string // key[item]#visit=status, sorted
	Tree     string   // git tree of the run branch head
	Commits  int      // task commits on the run branch
	MRs      int
	Comment  bool // the verification comment landed (at least once)
	Evidence map[string]int
	Valid    bool
	AuditOK  bool
}

// DESIGN §29 (Chaos) / M7 DoD: SIGKILL the server at random points of the
// demo workflow and restart it; the final result equals a run that was
// never killed. BLOOMERY_CHAOS_KILLS (at most, default 4; killing stops when
// the run ends) and BLOOMERY_CHAOS_SEED tune it.
func TestChaosServerKills(t *testing.T) {
	kills := 4
	if v, err := strconv.Atoi(os.Getenv("BLOOMERY_CHAOS_KILLS")); err == nil {
		kills = v
	}
	seed := uint64(time.Now().UnixNano())
	if v, err := strconv.ParseUint(os.Getenv("BLOOMERY_CHAOS_SEED"), 10, 64); err == nil {
		seed = v
	}
	t.Logf("BLOOMERY_CHAOS_SEED=%d BLOOMERY_CHAOS_KILLS=%d", seed, kills)
	want := chaosDemo(t, 0, rand.New(rand.NewPCG(seed, 1)))
	got := chaosDemo(t, kills, rand.New(rand.NewPCG(seed, 2)))
	require.Equal(t, want, got)
	require.Equal(t, "succeeded", got.Status)
}

// chaosDemo runs the demo workflow against a server subprocess, killing it
// `kills` times at random moments, and returns the outcome.
func chaosDemo(t *testing.T, kills int, rnd *rand.Rand) chaosOutcome {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	dbURL := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, dbURL)
	require.NoError(t, err)
	repo, err := demoRepo(ctx, dir)
	require.NoError(t, err)
	cfg := chaosServer{Listen: freeAddr(t), DatabaseURL: dbURL, UsersFile: filepath.Join(dir, "users.yaml"),
		Artifacts: filepath.Join(dir, "artifacts"), Key: filepath.Join(dir, "server-key.pem")}
	_, _, err = authn.EnsureDevUsers(cfg.UsersFile, authn.DevUserIDs)
	require.NoError(t, err)
	srv := &chaosProc{t: t, cfg: cfg}
	srv.start()
	t.Cleanup(srv.stop)
	url := "http://" + cfg.Listen
	as := func(user string) clients {
		tok, err := authn.TokenFor(cfg.UsersFile, user)
		require.NoError(t, err)
		return clientsFor(url, tok)
	}
	admin := as("admin")
	_, err = applyDemo(ctx, admin, repo, demoOptions{})
	require.NoError(t, err)
	tok, err := admin.admin.CreateJoinToken(ctx, connect.NewRequest(&bloomeryv1.CreateJoinTokenRequest{}))
	require.NoError(t, err)
	stopRunner, err := startDemoRunner(ctx, url, tok.Msg.GetToken(), filepath.Join(dir, "runner"), slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	t.Cleanup(stopRunner)

	trigger, reviewer := as(demoTrigger), as(demoReviewer)
	started, err := trigger.runs.StartRun(ctx, connect.NewRequest(&bloomeryv1.StartRunRequest{Project: demoProject, Workflow: demoWorkflow}))
	require.NoError(t, err)
	runID := started.Msg.GetRun().GetId()

	killCtx, stopKilling := context.WithCancel(ctx)
	killed := make(chan int, 1)
	go func() {
		n := 0
		defer func() { killed <- n }()
		for n < kills {
			select {
			case <-killCtx.Done():
				return
			case <-time.After(time.Duration(100+rnd.IntN(900)) * time.Millisecond):
			}
			srv.kill()
			n++
			select {
			case <-killCtx.Done():
				srv.start()
				return
			case <-time.After(time.Duration(rnd.IntN(500)) * time.Millisecond):
			}
			srv.start()
		}
	}()

	// The driver plays reviewer and CI, ignoring errors while the server is
	// down: every action is retried until the run moves on.
	var run *bloomeryv1.Run
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		resp, err := trigger.runs.GetRun(ctx, connect.NewRequest(&bloomeryv1.GetRunRequest{Id: runID}))
		if err != nil {
			continue
		}
		run = resp.Msg.GetRun()
		if s := run.GetStatus(); s == "succeeded" || s == "failed" || s == "canceled" {
			break
		}
		for _, n := range run.GetNodes() {
			switch {
			case n.GetKey() == "review" && n.GetStatus() == "waiting_approval":
				_, _ = reviewer.inbox.Approve(ctx, connect.NewRequest(&bloomeryv1.ApproveRequest{RunId: runID, NodeKey: "review", Comment: "chaos"}))
			case n.GetKey() == "ci" && n.GetStatus() == "waiting_signal":
				if sha, err := gitOut(ctx, repo, "rev-parse", run.GetBranch()); err == nil {
					payload, _ := structpb.NewStruct(map[string]any{"ref": run.GetBranch(), "sha": sha, "pipelineId": 1})
					_, _ = trigger.runs.SendSignal(ctx, connect.NewRequest(&bloomeryv1.SendSignalRequest{
						RunId: runID, Name: "ci.pipeline.succeeded", Payload: payload}))
				}
			}
		}
	}
	stopKilling()
	n := <-killed
	require.NotNil(t, run)
	t.Logf("run %s %s after %d server kills", runID, run.GetStatus(), n)
	if run.GetStatus() != "succeeded" {
		t.Logf("run error: %v", run.GetError())
		for _, nd := range run.GetNodes() {
			t.Logf("  %s#%d %s %v", nodeName(nd), nd.GetVisit(), nd.GetStatus(), nd.GetError())
		}
	}
	if kills > 0 {
		require.Positive(t, n, "the server was killed at least once before the run finished")
	}
	srv.waitReady()
	return chaosResult(t, as, repo, run)
}

func chaosResult(t *testing.T, as func(string) clients, repo string, run *bloomeryv1.Run) chaosOutcome {
	t.Helper()
	ctx := t.Context()
	o := chaosOutcome{Status: run.GetStatus(), Evidence: map[string]int{}}
	for _, n := range run.GetNodes() {
		o.Nodes = append(o.Nodes, fmt.Sprintf("%s#%d=%s", nodeName(n), n.GetVisit(), n.GetStatus()))
	}
	slices.Sort(o.Nodes)
	o.Tree = gitE(t, repo, "rev-parse", run.GetBranch()+"^{tree}")
	o.Commits = len(taskCommits(t, repo, run.GetBranch()))
	var mrs []scmlocal.MergeRequest
	require.Eventually(t, func() bool {
		var err error
		mrs, err = scmlocal.New(scmlocal.Config{}).ListMergeRequests(ctx, scm.RepoRef{Provider: scmlocal.Name, URL: repo})
		return err == nil && len(mrs) > 0 && len(mrs[0].Comments) > 0
	}, 20*time.Second, 100*time.Millisecond, "the verification comment lands")
	o.MRs, o.Comment = len(mrs), strings.Contains(mrs[0].Comments[0].Body, "Bloomery evidence verified")
	c := as(demoTrigger)
	b, err := c.evidence.ExportBundle(ctx, connect.NewRequest(&bloomeryv1.ExportBundleRequest{RunId: run.GetId()}))
	require.NoError(t, err)
	rep := evidence.VerifyJSON(b.Msg.GetBundle(), evidence.Options{})
	o.Valid = rep.Valid
	for _, e := range rep.Entries {
		o.Evidence[e.Kind]++
	}
	audit, err := as("admin").admin.AuditVerify(ctx, connect.NewRequest(&bloomeryv1.AuditVerifyRequest{}))
	require.NoError(t, err)
	o.AuditOK = audit.Msg.GetOk()
	return o
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

// chaosProc is the server subprocess.
type chaosProc struct {
	t   *testing.T
	cfg chaosServer
	mu  sync.Mutex
	cmd *exec.Cmd
}

func (p *chaosProc) start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	raw, err := json.Marshal(p.cfg)
	require.NoError(p.t, err)
	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec,noctx // the test binary itself; killed explicitly
	cmd.Env = append(os.Environ(), chaosServerEnv+"="+string(raw))
	require.NoError(p.t, cmd.Start())
	p.cmd = cmd
	p.waitReadyLocked()
}

// kill sends SIGKILL: no graceful shutdown, no deferred cleanup.
func (p *chaosProc) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGKILL)
	_ = p.cmd.Wait()
	p.cmd = nil
}

func (p *chaosProc) stop() { p.kill() }

func (p *chaosProc) waitReady() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waitReadyLocked()
}

func (p *chaosProc) waitReadyLocked() {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		d := net.Dialer{Timeout: 200 * time.Millisecond}
		if c, err := d.DialContext(p.t.Context(), "tcp", p.cfg.Listen); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.t.Fatalf("chaos server did not listen on %s", p.cfg.Listen)
}
