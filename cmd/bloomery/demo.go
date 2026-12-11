package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"google.golang.org/protobuf/types/known/structpb"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	"github.com/duongbinh2k1/bloomery/examples"
	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/devenv"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
	bloomeryrunner "github.com/duongbinh2k1/bloomery/runner"
)

// Demo parameters: users from authn.DevUserIDs with roles in
// examples/workflows/demo.yaml.
const (
	demoProject  = "greet"
	demoWorkflow = "demo"
	demoTrigger  = "alice"
	demoReviewer = "bob"
)

// demoResult is what a finished demo reports.
type demoResult struct {
	RunID, Status, Branch, Commit string
	MergeRequest                  *scmlocal.MergeRequest
	Verify                        *demoVerify
	Repo                          string
	Elapsed                       time.Duration
	// Bundle is the exported evidence bundle file; Evidence its report.
	Bundle   string
	Evidence *evidence.Report
	// Events are the event types the demo webhook received, in order.
	Events []string
	// Audit is the server's audit chain check after the run.
	Audit *bloomeryv1.AuditVerifyResponse
}

// demoStory is the foreach child whose verification report the demo
// prints: its first attempt fails the test check.
const demoStory = 0

// demoVerify is the part of the story's verify-report.json the
// demo prints.
type demoVerify struct {
	Result    string `json:"result"`
	FixRounds int    `json:"fixRounds"`
	Checks    []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"checks"`
}

// verifyReport reads the verify report the runner uploaded for node.
func verifyReport(ctx context.Context, c clients, runID, node string, item int) (*demoVerify, error) {
	list, err := c.runs.ListArtifacts(ctx, connect.NewRequest(&bloomeryv1.ListArtifactsRequest{RunId: runID}))
	if err != nil {
		return nil, rpcError("list artifacts", err)
	}
	var id string
	for _, a := range list.Msg.GetArtifacts() {
		if a.GetNodeKey() == node && a.ItemIndex != nil && int(a.GetItemIndex()) == item && a.GetName() == bloomeryrunner.VerifyReportArtifact {
			id = a.GetId() // the last visit wins
		}
	}
	if id == "" {
		return nil, nil
	}
	got, err := c.runs.GetArtifact(ctx, connect.NewRequest(&bloomeryv1.GetArtifactRequest{RunId: runID, Id: id}))
	if err != nil {
		return nil, rpcError("get artifact", err)
	}
	var v demoVerify
	if err := json.Unmarshal(got.Msg.GetContent(), &v); err != nil {
		return nil, fmt.Errorf("verify report: %w", err)
	}
	return &v, nil
}

func newDemoCmd() *cobra.Command {
	var dir string
	var keep bool
	var timeout time.Duration
	var opts demoOptions
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Run a full workflow locally: agent, gate, review, tests, merge request",
		Long: "Start an embedded PostgreSQL, a server and a runner, create a sample repository\n" +
			"from examples/demo-repo, apply examples/workflows/demo.yaml and run it with the mock\n" +
			"harness. The review is approved automatically through the API.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			ctx, stop := signalContext(cmd.Context())
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			if dir == "" {
				if dir, err = os.MkdirTemp("", "bloomery-demo-"); err != nil {
					return fmt.Errorf("demo dir: %w", err)
				}
				if !keep {
					defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
				}
			}
			res, err := runDemo(ctx, dir, opts, cmd.OutOrStdout(), slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn})))
			if err != nil {
				return err
			}
			if res.Status != "succeeded" {
				return fmt.Errorf("demo run %s ended %s", res.RunID, res.Status)
			}
			if keep {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "  inspect: git -C %s log --stat main..%s\n", res.Repo, res.Branch)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "directory for demo data (default: a temporary directory, removed afterwards)")
	cmd.Flags().BoolVar(&keep, "keep", false, "keep the temporary directory (repository, database) after the demo")
	cmd.Flags().DurationVar(&timeout, "timeout", 3*time.Minute, "give up after this long")
	cmd.Flags().Float64Var(&opts.NodeBudgetUSD, "node-budget", 0, "cap design at this many USD (e.g. 0.01): the reviewer rejects once,\n"+
		"the rework is blocked on budget, a local webhook receives budget.exceeded and the owner raises the ceiling")
	return cmd
}

// runDemo runs the demo in dir and reports progress to out.
func runDemo(ctx context.Context, dir string, opts demoOptions, out io.Writer, log *slog.Logger) (demoResult, error) {
	out = &lockedWriter{w: out} // the budget webhook prints from its own goroutine
	start := time.Now()
	step := func(format string, a ...any) { _, _ = fmt.Fprintf(out, "▸ "+format+"\n", a...) }

	pg, err := devenv.StartPostgres(ctx, devenv.PostgresOptions{Dir: filepath.Join(dir, "pg")})
	if err != nil {
		return demoResult{}, err
	}
	defer func() { _ = pg.Stop() }()
	if _, err := store.MigrateUp(ctx, pg.URL()); err != nil {
		return demoResult{}, err
	}
	step("embedded PostgreSQL ready (%s)", since(start))

	repo, err := demoRepo(ctx, dir)
	if err != nil {
		return demoResult{}, err
	}
	step("sample repository %s", repo)

	usersFile := filepath.Join(dir, devUsersFile)
	users, _, err := authn.EnsureDevUsers(usersFile, authn.DevUserIDs)
	if err != nil {
		return demoResult{}, err
	}
	hook, err := startDemoWebhook(ctx, opts, out)
	if err != nil {
		return demoResult{}, err
	}
	defer hook.close()
	srvCtx, stopServer := context.WithCancel(ctx)
	addrs := make(chan string, 1)
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- runServer(srvCtx, serveConfig{Listen: "127.0.0.1:0", DatabaseURL: pg.URL(), Users: users,
			ArtifactStore: server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": filepath.Join(dir, "artifacts")}},
			Signer:        server.DefaultSigner(filepath.Join(dir, "server-key.pem")),
			EventSinks:    hook.sinks(), Events: server.EventsConfig{PollInterval: 50 * time.Millisecond, RetryBase: 100 * time.Millisecond}},
			log, func(a string) { addrs <- a })
	}()
	defer func() {
		stopServer()
		if err := <-srvDone; err != nil {
			log.WarnContext(ctx, "demo server stopped", "error", err)
		}
	}()
	var url string
	select {
	case a := <-addrs:
		url = "http://" + a
	case err := <-srvDone:
		return demoResult{}, fmt.Errorf("server: %w", err)
	case <-ctx.Done():
		return demoResult{}, ctx.Err()
	}
	step("server listening on %s", url)

	as := func(user string) (clients, error) {
		tok, err := authn.TokenFor(usersFile, user)
		return clientsFor(url, tok), err
	}
	admin, err := as("admin")
	if err != nil {
		return demoResult{}, err
	}
	n, err := applyDemo(ctx, admin, repo, opts)
	if err != nil {
		return demoResult{}, err
	}
	step("applied %d resources from examples/workflows/demo.yaml", n)

	tok, err := admin.admin.CreateJoinToken(ctx, connect.NewRequest(&bloomeryv1.CreateJoinTokenRequest{}))
	if err != nil {
		return demoResult{}, rpcError("create join token", err)
	}
	stopRunner, err := startDemoRunner(ctx, url, tok.Msg.GetToken(), filepath.Join(dir, "runner"), log)
	if err != nil {
		return demoResult{}, err
	}
	defer stopRunner()
	step("runner registered (process sandbox, mock harness)")

	res, err := demoRun(ctx, as, out, opts, hook, repo)
	if err != nil {
		return res, err
	}
	res.Repo, res.Elapsed = repo, time.Since(start)
	if trigger, err := as(demoTrigger); err == nil {
		if res.Verify, err = verifyReport(ctx, trigger, res.RunID, "stories", demoStory); err != nil {
			return res, err
		}
		if res.Bundle, res.Evidence, err = exportDemoEvidence(ctx, trigger, res.RunID, dir); err != nil {
			return res, err
		}
	}
	audit, err := admin.admin.AuditVerify(ctx, connect.NewRequest(&bloomeryv1.AuditVerifyRequest{}))
	if err != nil {
		return res, rpcError("audit verify", err)
	}
	res.Audit = audit.Msg
	if res.Status == "succeeded" {
		if res.Commit, err = gitOut(ctx, repo, "rev-parse", res.Branch); err != nil {
			return res, err
		}
		mrs, err := scmlocal.New(scmlocal.Config{}).ListMergeRequests(ctx, scm.RepoRef{Provider: scmlocal.Name, URL: repo})
		if err != nil {
			return res, err
		}
		if len(mrs) > 0 {
			res.MergeRequest = &mrs[len(mrs)-1]
			if res.MergeRequest, err = waitMRComment(ctx, repo, len(mrs)-1); err != nil {
				return res, err
			}
		}
	}
	printDemoResult(out, res)
	return res, nil
}

func since(t time.Time) string { return time.Since(t).Round(100 * time.Millisecond).String() }

// demoRepo writes examples/demo-repo as a bare repository with one commit.
func demoRepo(ctx context.Context, dir string) (string, error) {
	// git runs inside work, so a relative dir would put the bare
	// repository under it.
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("demo repo: %w", err)
	}
	work := filepath.Join(dir, "demo-repo")
	sub, err := fs.Sub(examples.Demo, "demo-repo")
	if err != nil {
		return "", fmt.Errorf("demo repo: %w", err)
	}
	if err := os.CopyFS(work, sub); err != nil {
		return "", fmt.Errorf("demo repo: %w", err)
	}
	bare := filepath.Join(dir, "demo-repo.git")
	for _, args := range [][]string{
		{"init", "--quiet", "-b", "main"},
		{"add", "--all"},
		{"commit", "--quiet", "-m", "Initial commit"},
		{"init", "--quiet", "--bare", "-b", "main", bare},
		{"push", "--quiet", bare, "main"},
	} {
		if _, err := gitOut(ctx, work, args...); err != nil {
			return "", err
		}
	}
	return bare, nil
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Bloomery Demo", "GIT_AUTHOR_EMAIL=demo@bloomery.invalid",
		"GIT_COMMITTER_NAME=Bloomery Demo", "GIT_COMMITTER_EMAIL=demo@bloomery.invalid")
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(raw)))
	}
	return strings.TrimSpace(string(raw)), nil
}

// applyDemo applies examples/workflows/demo.yaml with the repository path.
func applyDemo(ctx context.Context, c clients, repo string, opts demoOptions) (int, error) {
	raw, err := examples.Demo.ReadFile("workflows/demo.yaml")
	if err != nil {
		return 0, fmt.Errorf("demo resources: %w", err)
	}
	f, err := os.CreateTemp("", "bloomery-demo-*.yaml")
	if err != nil {
		return 0, fmt.Errorf("demo resources: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	doc := strings.ReplaceAll(string(raw), examples.DemoRepoPlaceholder, `"`+repo+`"`)
	if opts.NodeBudgetUSD > 0 {
		const verify = "policy: {defaults: {verify: {maxFixRounds: 2}}}"
		doc = strings.Replace(doc, verify, fmt.Sprintf("policy: {defaults: {verify: {maxFixRounds: 2}, budget: {nodeUsdMax: %g}}}",
			opts.NodeBudgetUSD), 1)
	}
	if _, err := f.WriteString(doc); err != nil {
		return 0, fmt.Errorf("demo resources: %w", err)
	}
	if err := f.Close(); err != nil {
		return 0, fmt.Errorf("demo resources: %w", err)
	}
	objs, err := loadObjects([]string{f.Name()})
	if err != nil {
		return 0, err
	}
	api.SortForApply(objs)
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	for _, o := range objs {
		if _, err := applyOne(cmd, c, o, false); err != nil {
			return 0, err
		}
	}
	return len(objs), nil
}

func startDemoRunner(ctx context.Context, url, token, dir string, log *slog.Logger) (func(), error) {
	rctx, cancel := context.WithCancel(ctx)
	r, err := bloomeryrunner.New(rctx, bloomeryrunner.Config{
		Server: url, Name: "demo-runner", JoinToken: token,
		CredentialFile: filepath.Join(dir, "secrets", "credential"), KeyFile: filepath.Join(dir, "secrets", "runner.key"),
		CacheDir: filepath.Join(dir, "cache"), WorkDir: filepath.Join(dir, "work"),
	}, log)
	if err != nil {
		cancel()
		return nil, err
	}
	done := make(chan struct{})
	go func() { _ = r.Run(rctx); close(done) }()
	return func() { cancel(); <-done }, nil
}

// demoRun starts the run, approves the review as the reviewer and follows
// the nodes until the run ends.
func demoRun(ctx context.Context, as func(string) (clients, error), out io.Writer, opts demoOptions, hook *demoWebhook, repo string) (demoResult, error) {
	trigger, err := as(demoTrigger)
	if err != nil {
		return demoResult{}, err
	}
	reviewer, err := as(demoReviewer)
	if err != nil {
		return demoResult{}, err
	}
	owner, err := as("admin")
	if err != nil {
		return demoResult{}, err
	}
	rejected, raised := opts.NodeBudgetUSD <= 0, opts.NodeBudgetUSD <= 0
	started, err := trigger.runs.StartRun(ctx, connect.NewRequest(&bloomeryv1.StartRunRequest{Project: demoProject, Workflow: demoWorkflow}))
	if err != nil {
		return demoResult{}, rpcError("start run", err)
	}
	run := started.Msg.GetRun()
	_, _ = fmt.Fprintf(out, "▸ run %s started by %s on branch %s\n", run.GetId(), demoTrigger, run.GetBranch())
	seen := map[string]string{}
	approved, signaled := false, false
	for {
		resp, err := trigger.runs.GetRun(ctx, connect.NewRequest(&bloomeryv1.GetRunRequest{Id: run.GetId()}))
		if err != nil {
			return demoResult{}, rpcError("get run", err)
		}
		run = resp.Msg.GetRun()
		for _, n := range run.GetNodes() {
			key := fmt.Sprintf("%s#%d", nodeName(n), n.GetVisit())
			if seen[key] == n.GetStatus() {
				continue
			}
			seen[key] = n.GetStatus()
			_, _ = fmt.Fprintf(out, "    %-10s %s\n", nodeName(n), n.GetStatus())
			if n.GetKey() == "review" && n.GetStatus() == "waiting_approval" && !rejected {
				if _, err := reviewer.inbox.Reject(ctx, connect.NewRequest(&bloomeryv1.RejectRequest{
					RunId: run.GetId(), NodeKey: "review", Comment: "please rework (bloomery demo --node-budget)"})); err != nil {
					return demoResult{}, rpcError("reject review", err)
				}
				rejected = true
				_, _ = fmt.Fprintf(out, "    %-10s rejected by %s (automatically)\n", "review", demoReviewer)
				continue
			}
			if n.GetKey() == "ci" && n.GetStatus() == "waiting_signal" && !signaled {
				if err := demoPipeline(ctx, trigger, repo, run, out); err != nil {
					return demoResult{}, err
				}
				signaled = true
			}
			if n.GetKey() == "design" && n.GetStatus() == "blocked" && !raised {
				if err := raiseDemoBudget(ctx, owner, hook, run.GetId(), opts, out); err != nil {
					return demoResult{}, err
				}
				raised = true
			}
			if n.GetKey() == "review" && n.GetStatus() == "waiting_approval" && !approved && raised {
				if _, err := reviewer.inbox.Approve(ctx, connect.NewRequest(&bloomeryv1.ApproveRequest{
					RunId: run.GetId(), NodeKey: "review", Comment: "auto-approved by bloomery demo"})); err != nil {
					return demoResult{}, rpcError("approve review", err)
				}
				approved = true
				_, _ = fmt.Fprintf(out, "    %-10s approved by %s (automatically)\n", "review", demoReviewer)
			}
		}
		switch run.GetStatus() {
		case "succeeded", "failed", "canceled":
			return demoResult{RunID: run.GetId(), Status: run.GetStatus(), Branch: run.GetBranch(), Events: hook.received()}, nil
		}
		select {
		case <-ctx.Done():
			return demoResult{}, fmt.Errorf("demo run %s: %w", run.GetId(), ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// exportDemoEvidence writes the run's evidence bundle to dir/evidence.json
// and verifies it offline.
func exportDemoEvidence(ctx context.Context, c clients, runID, dir string) (string, *evidence.Report, error) {
	resp, err := c.evidence.ExportBundle(ctx, connect.NewRequest(&bloomeryv1.ExportBundleRequest{RunId: runID}))
	if err != nil {
		return "", nil, rpcError("export evidence", err)
	}
	path := filepath.Join(dir, "evidence.json")
	if err := os.WriteFile(path, append(resp.Msg.GetBundle(), '\n'), 0o644); err != nil { //nolint:gosec // a public bundle
		return "", nil, fmt.Errorf("write evidence: %w", err)
	}
	rep := evidence.VerifyJSON(resp.Msg.GetBundle(), evidence.Options{})
	server, err := c.evidence.VerifyRun(ctx, connect.NewRequest(&bloomeryv1.VerifyRunRequest{RunId: runID}))
	if err != nil {
		return "", nil, rpcError("verify run", err)
	}
	if server.Msg.GetValid() != rep.Valid {
		return "", nil, fmt.Errorf("evidence: the server says valid=%v, the offline check %v", server.Msg.GetValid(), rep.Valid)
	}
	return path, &rep, nil
}

func printDemoResult(out io.Writer, r demoResult) {
	mark := "✓"
	if r.Status != "succeeded" {
		mark = "✗"
	}
	_, _ = fmt.Fprintf(out, "%s run %s %s in %s\n", mark, r.RunID, r.Status, r.Elapsed.Round(100*time.Millisecond))
	if r.Commit != "" {
		_, _ = fmt.Fprintf(out, "  branch %s at %s\n", r.Branch, r.Commit)
	}
	if v := r.Verify; v != nil {
		var checks []string
		for _, c := range v.Checks {
			checks = append(checks, c.Name+" "+c.Status)
		}
		_, _ = fmt.Fprintf(out, "  verify (stories[%d]) %s, fixRounds = %d: %s\n", demoStory, v.Result, v.FixRounds, strings.Join(checks, ", "))
	}
	if mr := r.MergeRequest; mr != nil {
		_, _ = fmt.Fprintf(out, "  merge request !%d %q: %s → %s\n", mr.Number, mr.Title, mr.SourceBranch, mr.TargetBranch)
		if len(mr.Comments) > 0 {
			first, _, _ := strings.Cut(mr.Comments[0].Body, "\n")
			_, _ = fmt.Fprintf(out, "    comment: %s\n", strings.ReplaceAll(first, "**", ""))
		}
	}
	if e := r.Evidence; e != nil {
		state, low := "valid", 0
		if !e.Valid {
			state = "INVALID"
		}
		for _, x := range e.Entries {
			if x.LowAssurance {
				low++
			}
		}
		_, _ = fmt.Fprintf(out, "  evidence %s: %d attestations, %d task low-assurance (process sandbox): bloomery verify %s\n",
			state, len(e.Entries), low, r.Bundle)
	}
	if a := r.Audit; a != nil {
		if a.GetOk() {
			_, _ = fmt.Fprintf(out, "  audit chain ok: %d entries\n", a.GetEntries())
		} else {
			_, _ = fmt.Fprintf(out, "  audit chain BROKEN at entry %d: %s\n", a.GetBrokenId(), a.GetBrokenReason())
		}
	}
}

// demoPipeline plays the CI system: once the run branch is tested it sends
// ci.pipeline.succeeded with the payload an SCM webhook would carry.
func demoPipeline(ctx context.Context, c clients, repo string, run *bloomeryv1.Run, out io.Writer) error {
	sha, err := gitOut(ctx, repo, "rev-parse", run.GetBranch())
	if err != nil {
		return err
	}
	payload, err := structpb.NewStruct(map[string]any{"ref": run.GetBranch(), "sha": sha, "pipelineId": 1, "status": "success"})
	if err != nil {
		return fmt.Errorf("signal payload: %w", err)
	}
	if _, err := c.runs.SendSignal(ctx, connect.NewRequest(&bloomeryv1.SendSignalRequest{
		RunId: run.GetId(), Name: "ci.pipeline.succeeded", Payload: payload})); err != nil {
		return rpcError("send signal", err)
	}
	_, _ = fmt.Fprintf(out, "    %-10s ci.pipeline.succeeded sent for %s (as a CI pipeline would)\n", "ci", sha[:12])
	return nil
}

// waitMRComment waits for the server's verification comment on the merge
// request (DESIGN §18.2), which follows the run attestation.
func waitMRComment(ctx context.Context, repo string, i int) (*scmlocal.MergeRequest, error) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		mrs, err := scmlocal.New(scmlocal.Config{}).ListMergeRequests(ctx, scm.RepoRef{Provider: scmlocal.Name, URL: repo})
		if err != nil {
			return nil, err
		}
		if len(mrs[i].Comments) > 0 || time.Now().After(deadline) {
			return &mrs[i], nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// lockedWriter serializes writes from several goroutines.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
