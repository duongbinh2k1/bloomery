//go:build integration

package runnerapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/attest"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	_ "github.com/duongbinh2k1/bloomery/plugins/action-scm"
	artifactfs "github.com/duongbinh2k1/bloomery/plugins/artifact-fs"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

type fx struct {
	arts artifact.Store
	svc  *Service
	runs *runs.Service
	eng  *engine.Engine
	st   *store.Store
	res  *resource.Service
	bare string
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func localSCM(name string) (scm.Provider, error) {
	if name != scmlocal.Name {
		return nil, os.ErrNotExist
	}
	return scmlocal.New(scmlocal.Config{}), nil
}

func setup(t *testing.T, opts Options) fx {
	t.Helper()
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	rbac := &authz.RBAC{OrgAdmins: []string{"bootstrap"}}
	res := resource.NewService(st, resource.Options{Authorizer: rbac})
	rbac.Source = res

	dir := t.TempDir()
	bare := filepath.Join(dir, "code.git")
	gitRun(t, dir, "init", "--bare", "-b", "main", bare)
	work := filepath.Join(dir, "w")
	gitRun(t, dir, "clone", bare, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte("hi"), 0o600))
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "push", "origin", "HEAD:main")

	for _, doc := range []string{
		`{"kind":"Organization","metadata":{"name":"acme"},"spec":{"admins":["root"]}}`,
		`{"kind":"Unit","metadata":{"name":"dev","scope":"org"},"spec":{}}`,
		`{"kind":"Project","metadata":{"name":"code","scope":"unit/dev"},
		  "spec":{"repo":{"provider":"local","url":"` + bare + `"},"members":["cody"],"defaultBranch":"main"}}`,
		`{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},"spec":{"harness":"mock","maxTurns":7}}`,
		`{"kind":"SandboxTemplate","metadata":{"name":"box","scope":"org"},"spec":{"image":"local","isolation":"process"}}`,
		`{"kind":"Workflow","metadata":{"name":"build","scope":"project/code"},
		  "spec":{"start":"impl","nodes":{
		    "impl":{"type":"agent","agent":"coder","sandbox":"box","prompt":"go","next":"mr"},
		    "mr":{"type":"action","action":"scm.openMergeRequest","with":{"title":"Demo"}}}}}`,
	} {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		_, err = res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err, obj.Ref())
	}
	eng, err := engine.New(st, engine.Options{})
	require.NoError(t, err)
	arts, err := artifactfs.New(artifactfs.Config{Dir: t.TempDir()})
	require.NoError(t, err)
	return fx{
		svc:  New(st, rbac, arts, localSCM, opts, nil),
		runs: runs.New(st, res, rbac, nil, runs.WithSCM(localSCM)),
		eng:  eng, st: st, res: res, bare: bare, arts: arts,
	}
}

func (f fx) settle(t *testing.T) {
	t.Helper()
	for range 200 {
		did, err := f.eng.Step(t.Context())
		require.NoError(t, err)
		if !did {
			return
		}
	}
	t.Fatal("engine did not settle")
}

func (f fx) register(t *testing.T, name string) Runner {
	t.Helper()
	return f.registerWith(t, name, "process")
}

func (f fx) registerWith(t *testing.T, name, isolation string) Runner {
	t.Helper()
	tok, _, err := f.svc.CreateJoinToken(t.Context(), "root", "", 0)
	require.NoError(t, err)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	reg, err := f.svc.Register(t.Context(), RegisterInput{JoinToken: tok, Name: name, PublicKey: der,
		Harnesses: []string{"mock"}, Provider: "process", Isolation: isolation})
	require.NoError(t, err)
	r, err := f.svc.Authenticate(t.Context(), reg.Credential)
	require.NoError(t, err)
	runnerKeys.Store(r.KeyID, priv)
	return r
}

// runnerKeys holds the test runners' private keys by key id.
var runnerKeys sync.Map

type keySigner struct {
	id  string
	key ed25519.PrivateKey
}

func (k keySigner) KeyID() string { return k.id }
func (k keySigner) Sign(_ context.Context, p []byte) ([]byte, error) {
	return ed25519.Sign(k.key, p), nil
}

// signResult signs res as runner `by` would, for the task leased in l; edit
// changes the predicate first.
func signResult(t *testing.T, by Runner, l *Lease, res Result, edit func(*evidence.TaskPredicate)) Result {
	t.Helper()
	var subj []evidence.Subject
	if res.Commit != "" {
		subj = append(subj, evidence.Subject{Name: evidence.SubjectCommit, Digest: map[string]string{"gitCommit": res.Commit}})
	}
	for _, a := range res.Artifacts {
		name := a.Name
		if name == "" {
			name = path.Base(a.Path)
		}
		subj = append(subj, evidence.Subject{Name: evidence.SubjectArtifact + name, Digest: map[string]string{"sha256": hex.EncodeToString(a.SHA256)}})
	}
	p := evidence.TaskPredicate{TaskID: audit.UUIDString(l.Task.ID), RunID: audit.UUIDString(l.Task.RunID),
		RunnerID: audit.UUIDString(by.ID), JobSpecDigest: hex.EncodeToString(l.JobSpecHash), Isolation: by.Isolation,
		Succeeded: res.Succeeded, Attempts: 1, Changes: res.Changes}
	if edit != nil {
		edit(&p)
	}
	st, err := evidence.NewStatement(evidence.TaskPredicateType, subj, p)
	require.NoError(t, err)
	key, ok := runnerKeys.Load(by.KeyID)
	require.True(t, ok)
	env, err := evidence.SignStatement(t.Context(), keySigner{id: by.KeyID, key: key.(ed25519.PrivateKey)}, st)
	require.NoError(t, err)
	res.Attestation, err = json.Marshal(env)
	require.NoError(t, err)
	return res
}

// pushRunBranch plays the runner's push: a commit on the run branch.
func (f fx) pushRunBranch(t *testing.T, branch string) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "w")
	gitRun(t, filepath.Dir(work), "clone", f.bare, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "feature.txt"), []byte("x"), 0o600))
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "feature")
	gitRun(t, work, "push", "origin", "HEAD:refs/heads/"+branch)
	return gitRun(t, work, "rev-parse", "HEAD")
}

func reason(err error) resource.Reason {
	var ae *resource.AdmissionError
	if errors.As(err, &ae) {
		return ae.Reason
	}
	return ""
}

func TestJoinTokens(t *testing.T) {
	f := setup(t, Options{})
	ctx := t.Context()

	_, _, err := f.svc.CreateJoinToken(ctx, "cody", "", 0)
	require.Equal(t, resource.ReasonForbidden, reason(err))
	_, _, err = f.svc.CreateJoinToken(ctx, "root", "", 30*24*time.Hour)
	require.Equal(t, resource.ReasonInvalid, reason(err))

	tok, exp, err := f.svc.CreateJoinToken(ctx, "root", "", 0)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(tok, joinTokenPrefix))
	require.WithinDuration(t, time.Now().Add(time.Hour), exp, time.Minute)

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	in := RegisterInput{JoinToken: "blj_wrong", Name: "r1", PublicKey: der, Harnesses: []string{"mock"}, Isolation: "process"}
	_, err = f.svc.Register(ctx, in)
	require.ErrorIs(t, err, ErrUnauthenticated)

	in.JoinToken = tok
	reg, err := f.svc.Register(ctx, in)
	require.NoError(t, err)
	require.Equal(t, DefaultPool, reg.Pool)
	require.True(t, strings.HasPrefix(reg.Credential, credentialPrefix))

	// Single use.
	in.Name = "r2"
	_, err = f.svc.Register(ctx, in)
	require.ErrorIs(t, err, ErrUnauthenticated)

	r, err := f.svc.Authenticate(ctx, reg.Credential)
	require.NoError(t, err)
	require.Equal(t, reg.RunnerID, audit.UUIDString(r.ID))
	_, err = f.svc.Authenticate(ctx, reg.Credential+"x")
	require.ErrorIs(t, err, ErrUnauthenticated)

	list, err := f.svc.ListRunners(ctx, "root")
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NotEmpty(t, list[0].KeyID)

	require.NoError(t, f.svc.RevokeRunner(ctx, "root", reg.RunnerID))
	_, err = f.svc.Authenticate(ctx, reg.Credential)
	require.ErrorIs(t, err, ErrUnauthenticated)
}

func TestLeaseCompleteAndOpenMergeRequest(t *testing.T) {
	f := setup(t, Options{PollInterval: 20 * time.Millisecond})
	ctx := t.Context()
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")

	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)

	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l)
	sum := sha256.Sum256(l.JobSpec)
	require.Equal(t, sum[:], l.JobSpecHash)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(l.JobSpec, &spec))
	require.Equal(t, audit.UUIDString(l.Task.ID), spec["taskId"])

	// Nothing left for the second runner, and it waits at most its wait.
	start := time.Now()
	none, err := f.svc.Lease(ctx, r2, 100*time.Millisecond)
	require.NoError(t, err)
	require.Nil(t, none)
	require.Less(t, time.Since(start), 2*time.Second)

	tid := audit.UUIDString(l.Task.ID)
	_, err = f.svc.Heartbeat(ctx, r1, tid, l.LeaseID)
	require.NoError(t, err)
	_, err = f.svc.Heartbeat(ctx, r2, tid, l.LeaseID)
	require.ErrorIs(t, err, ErrLeaseLost)

	truncated, err := f.svc.AppendLogs(ctx, r1, tid, l.LeaseID, []LogChunk{{Seq: 1, Stream: "stdout", Data: []byte("hello\n")}})
	require.NoError(t, err)
	require.False(t, truncated)
	logs, err := f.svc.TaskLogs(ctx, l.Task.ID, 0, 10)
	require.NoError(t, err)
	require.Len(t, logs, 1)

	content := []byte("# design\n")
	csum := sha256.Sum256(content)
	_, err = f.svc.UploadArtifact(ctx, r1, tid, l.LeaseID, "../escape", csum[:], content)
	require.Equal(t, resource.ReasonInvalid, reason(err))
	uri, err := f.svc.UploadArtifact(ctx, r1, tid, l.LeaseID, "docs/design.md", csum[:], content)
	require.NoError(t, err)
	require.NotEmpty(t, uri)

	commit := f.pushRunBranch(t, v.Row.Branch)
	res := Result{Succeeded: true, Commit: commit, Branch: v.Row.Branch, Outputs: map[string]any{"summary": "done"},
		Artifacts: []ArtifactRef{{Path: "docs/design.md", SHA256: csum[:], Size: int64(len(content))}}, Usage: Usage{CostUSD: 0.25},
		Changes: &evidence.Changes{Files: []string{"docs/design.md"}, FileCount: 1, Added: 1}}

	_, err = f.svc.Complete(ctx, r1, tid, l.LeaseID, "k1", []byte("bad"), res)
	require.Equal(t, resource.ReasonInvalid, reason(err))
	// The task attestation is required and must match lease and result.
	for name, bad := range map[string]Result{
		"missing":         res,
		"other key":       func() Result { a := signResult(t, r2, l, res, nil); return a }(),
		"other runner id": signResult(t, r1, l, res, func(p *evidence.TaskPredicate) { p.RunnerID = audit.UUIDString(r2.ID) }),
		"wrong digest":    signResult(t, r1, l, res, func(p *evidence.TaskPredicate) { p.JobSpecDigest = "00" }),
		"wrong outcome":   signResult(t, r1, l, res, func(p *evidence.TaskPredicate) { p.Succeeded = false }),
		// ADR 0046: the change list must be the attested one, and well formed.
		"changes not attested": signResult(t, r1, l, res, func(p *evidence.TaskPredicate) { p.Changes = nil }),
		"other changes": signResult(t, r1, l, res, func(p *evidence.TaskPredicate) {
			p.Changes = &evidence.Changes{Files: []string{"README"}, FileCount: 1}
		}),
		"changes leave the repository": func() Result {
			other := res
			other.Changes = &evidence.Changes{Files: []string{"../etc/passwd"}, FileCount: 1}
			return signResult(t, r1, l, other, nil)
		}(),
		"other commit": func() Result {
			other := res
			other.Commit = "0000000000000000000000000000000000000000"
			a := signResult(t, r1, l, other, nil)
			res2 := res
			res2.Attestation = a.Attestation
			return res2
		}(),
		"tampered": func() Result {
			a := signResult(t, r1, l, res, nil)
			a.Attestation = []byte(strings.Replace(string(a.Attestation), `"payload":"ey`, `"payload":"ez`, 1))
			return a
		}(),
	} {
		_, err = f.svc.Complete(ctx, r1, tid, l.LeaseID, "k1", l.JobSpecHash, bad)
		require.Equal(t, resource.ReasonInvalid, reason(err), name)
	}
	res = signResult(t, r1, l, res, nil)
	status, err := f.svc.Complete(ctx, r1, tid, l.LeaseID, "k1", l.JobSpecHash, res)
	require.NoError(t, err)
	require.Equal(t, "succeeded", status)
	// A retry is answered from the record; a different key is not.
	status, err = f.svc.Complete(ctx, r1, tid, l.LeaseID, "k1", l.JobSpecHash, res)
	require.NoError(t, err)
	require.Equal(t, "succeeded", status)
	_, err = f.svc.Complete(ctx, r1, tid, l.LeaseID, "k2", l.JobSpecHash, res)
	require.ErrorIs(t, err, ErrLeaseLost)
	atts, err := f.st.Queries().ListRunAttestations(ctx, l.Task.RunID)
	require.NoError(t, err)
	require.Len(t, atts, 1, "stored once despite the retry")
	require.Equal(t, attest.SubjectKindTask, atts[0].SubjectKind)
	require.Equal(t, r1.KeyID, atts[0].KeyID)

	q := f.st.Queries()
	stored, err := f.runs.GetRun(ctx, "cody", audit.UUIDString(v.Row.ID))
	require.NoError(t, err)
	require.Equal(t, res.Changes, stored.State.Tasks[0].Changes, "the attested changes are kept with the result")
	arts, err := q.ListTaskArtifacts(ctx, l.Task.ID)
	require.NoError(t, err)
	require.Len(t, arts, 1)

	// The engine moves on to the action node; the server runs it.
	f.settle(t)
	did, err := f.svc.StepAction(ctx)
	require.NoError(t, err)
	require.True(t, did)
	f.settle(t)

	got, err := f.runs.GetRun(ctx, "cody", audit.UUIDString(v.Row.ID))
	require.NoError(t, err)
	require.Equal(t, engine.RunSucceeded, got.State.Run.Status)
	mrs, err := q.ListMergeRequests(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, commit, mrs[0].SourceSha)
	require.Equal(t, "main", mrs[0].TargetBranch)
	local, err := scmlocal.New(scmlocal.Config{}).ListMergeRequests(ctx, scm.RepoRef{Provider: "local", URL: f.bare})
	require.NoError(t, err)
	require.Len(t, local, 1)
	require.Equal(t, "Demo", local[0].Title)
}

func TestExpiredLeaseIsReleasedToAnotherRunner(t *testing.T) {
	f := setup(t, Options{Lease: 500 * time.Millisecond, PollInterval: 20 * time.Millisecond})
	ctx := t.Context()
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)

	l1, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l1)
	time.Sleep(700 * time.Millisecond)
	n, err := f.eng.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	f.settle(t)

	l2, err := f.svc.Lease(ctx, r2, time.Second)
	require.NoError(t, err)
	require.NotNil(t, l2)
	require.Equal(t, l1.Task.ID, l2.Task.ID)
	require.NotEqual(t, l1.LeaseID, l2.LeaseID)

	tid := audit.UUIDString(l1.Task.ID)
	_, err = f.svc.Heartbeat(ctx, r1, tid, l1.LeaseID)
	require.ErrorIs(t, err, ErrLeaseLost)
	_, err = f.svc.Complete(ctx, r1, tid, l1.LeaseID, "k", l1.JobSpecHash, signResult(t, r1, l1, Result{Succeeded: true}, nil))
	require.ErrorIs(t, err, ErrLeaseLost)
	status, err := f.svc.Complete(ctx, r2, tid, l2.LeaseID, "k", l2.JobSpecHash,
		signResult(t, r2, l2, Result{Succeeded: false, ErrorMessage: "boom"}, nil))
	require.NoError(t, err)
	require.Equal(t, "failed", status)

	var row db.Task
	row, err = f.st.Queries().GetTask(ctx, l1.Task.ID)
	require.NoError(t, err)
	require.Equal(t, int32(1), row.LeaseCount) // counts expiries (DESIGN §7.2)
}

// A lease and its heartbeats run on the database's clock, the one the
// engine sweeps expired leases by (ADR 0010). With the server's clock an
// hour behind, a lease stamped by it would be swept at once; an hour
// ahead, a dead runner's task would wait an hour to be leased again.
func TestLeaseRunsOnTheDatabaseClock(t *testing.T) {
	for name, skew := range map[string]time.Duration{"server behind": -time.Hour, "server ahead": time.Hour} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, Options{Lease: 2 * time.Second, PollInterval: 20 * time.Millisecond})
			f.svc.now = func() time.Time { return time.Now().Add(skew) }
			ctx := t.Context()
			r := f.register(t, "r1")
			_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
			require.NoError(t, err)
			f.settle(t)

			l, err := f.svc.Lease(ctx, r, 0)
			require.NoError(t, err)
			require.NotNil(t, l)
			n, err := f.eng.Sweep(ctx)
			require.NoError(t, err)
			require.Zero(t, n, "a fresh lease is live")
			_, err = f.svc.Heartbeat(ctx, r, audit.UUIDString(l.Task.ID), l.LeaseID)
			require.NoError(t, err, "a live lease takes a heartbeat")

			time.Sleep(2500 * time.Millisecond)
			n, err = f.eng.Sweep(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, n, "the lease ends when its time is up")
		})
	}
}

// DESIGN §28 (sandbox escape): a task whose template or policy asks for
// container isolation is never leased to a runner that offers less.
func TestLeaseHonoursIsolation(t *testing.T) {
	f := setup(t, Options{PollInterval: 20 * time.Millisecond})
	ctx := t.Context()
	for _, doc := range []string{
		`{"kind":"SandboxTemplate","metadata":{"name":"strict","scope":"org"},"spec":{"image":"alpine","isolation":"container"}}`,
		`{"kind":"Workflow","metadata":{"name":"strict","scope":"project/code"},
		  "spec":{"start":"impl","nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"strict","prompt":"go"}}}}`,
	} {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		_, err = f.res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err, obj.Ref())
	}
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "strict", nil)
	require.NoError(t, err)
	f.settle(t)

	weak := f.registerWith(t, "weak", "process")
	l, err := f.svc.Lease(ctx, weak, 0)
	require.NoError(t, err)
	require.Nil(t, l, "a process runner cannot take a container task")

	strong := f.registerWith(t, "strong", "container")
	l, err = f.svc.Lease(ctx, strong, 0)
	require.NoError(t, err)
	require.NotNil(t, l, "a container runner can")
}

// TestMcpPinMismatchIsAudited (ADR 0025): a task the runner failed with
// mcp_pin_mismatch gets its own audit entry and event, in the completion
// transaction, besides task.complete.
func TestMcpPinMismatchIsAudited(t *testing.T) {
	f := setup(t, Options{})
	ctx := t.Context()
	r := f.register(t, "r1")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r, time.Second)
	require.NoError(t, err)
	require.NotNil(t, l)
	tid := audit.UUIDString(l.Task.ID)
	msg := `jira: tool "delete_issue" is not pinned`
	status, err := f.svc.Complete(ctx, r, tid, l.LeaseID, "k", l.JobSpecHash,
		signResult(t, r, l, Result{Succeeded: false, ErrorCode: mcp.TaskErrorPinMismatch, ErrorMessage: msg}, nil))
	require.NoError(t, err)
	require.Equal(t, "failed", status)

	q := f.st.Queries()
	org, err := q.GetLiveOrganization(ctx)
	require.NoError(t, err)
	entries, err := q.ListAudit(ctx, db.ListAuditParams{OrgID: org.ID, ID: 0, Limit: 1000})
	require.NoError(t, err)
	var found map[string]any
	for _, e := range entries {
		if e.Action == AuditActionMcpPinMismatch {
			require.Nil(t, found, "one entry")
			require.Equal(t, "task/"+tid, e.Target)
			require.NoError(t, json.Unmarshal(e.Data, &found))
		}
	}
	require.NotNil(t, found)
	require.Equal(t, msg, found["violations"])
	require.Equal(t, audit.UUIDString(l.Task.RunID), found["runId"])
}
