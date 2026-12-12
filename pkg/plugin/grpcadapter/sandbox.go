package grpcadapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"
	"time"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// chunkSize bounds stdin and output messages.
const chunkSize = 32 << 10

type sandboxPlugin struct {
	grpcOnly
	factory plugin.Factory[sandbox.Provider]
}

func (p *sandboxPlugin) GRPCServer(_ *goplugin.GRPCBroker, s *grpc.Server) error {
	pb.RegisterSandboxProviderServer(s, &sandboxServer{gate: &initGate[sandbox.Provider]{factory: p.factory}, table: newSandboxTable()})
	return nil
}

func (p *sandboxPlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return &sandboxClient{c: pb.NewSandboxProviderClient(c)}, nil
}

// sandboxTable holds the sandboxes a server exposes by id.
type sandboxTable struct {
	mu        sync.Mutex
	live      map[string]*tableEntry
	destroyed map[string]bool
}

type tableEntry struct {
	sb   sandbox.Sandbox
	refs int
}

func newSandboxTable() *sandboxTable {
	return &sandboxTable{live: map[string]*tableEntry{}, destroyed: map[string]bool{}}
}

// add registers sb; every add needs a matching release unless the
// sandbox is destroyed through the table.
func (t *sandboxTable) add(sb sandbox.Sandbox) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.live[sb.ID()]; ok {
		e.refs++
		return
	}
	t.live[sb.ID()] = &tableEntry{sb: sb, refs: 1}
}

func (t *sandboxTable) release(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.live[id]; ok {
		if e.refs--; e.refs <= 0 {
			delete(t.live, id)
		}
	}
}

func (t *sandboxTable) get(id string) (sandbox.Sandbox, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.live[id]; ok {
		return e.sb, nil
	}
	if t.destroyed[id] {
		return nil, status.Errorf(codes.FailedPrecondition, "sandbox %s was destroyed", id)
	}
	return nil, status.Errorf(codes.NotFound, "unknown sandbox %q", id)
}

// sandboxServer serves a provider (plugin side) or, with a nil gate, the
// sandboxes the host lends a harness plugin.
type sandboxServer struct {
	pb.UnimplementedSandboxProviderServer
	gate  *initGate[sandbox.Provider]
	table *sandboxTable
}

func (s *sandboxServer) provider() (sandbox.Provider, error) {
	if s.gate == nil {
		return nil, status.Error(codes.Unimplemented, "no sandbox provider here")
	}
	return s.gate.get()
}

func (s *sandboxServer) Init(ctx context.Context, req *pb.InitRequest) (*pb.InitResponse, error) {
	if s.gate == nil {
		return nil, status.Error(codes.Unimplemented, "no sandbox provider here")
	}
	return s.gate.init(ctx, req)
}

func (s *sandboxServer) Info(context.Context, *pb.Empty) (*pb.SandboxProviderInfo, error) {
	p, err := s.provider()
	if err != nil {
		return nil, err
	}
	i := p.Info()
	return &pb.SandboxProviderInfo{Name: i.Name, Isolation: string(i.Isolation), Snapshot: i.Features.Snapshot,
		Pause: i.Features.Pause, EgressControl: i.Features.EgressControl}, nil
}

func (s *sandboxServer) Create(ctx context.Context, req *pb.CreateSandboxRequest) (*pb.SandboxRef, error) {
	p, err := s.provider()
	if err != nil {
		return nil, err
	}
	spec := sandbox.Spec{
		Template: sandbox.TemplateRef{Name: req.GetTemplateName(), Image: req.GetTemplateImage(), Digest: req.GetTemplateDigest()},
		CPU:      int(req.GetCpu()), MemoryMB: int(req.GetMemoryMb()), DiskMB: int(req.GetDiskMb()),
		Egress:  sandbox.EgressPolicy{Allow: req.GetEgressAllow()},
		Env:     req.GetEnv(),
		Workdir: req.GetWorkdir(),
		Timeout: time.Duration(req.GetTimeoutMs()) * time.Millisecond,
	}
	for _, m := range req.GetMounts() {
		spec.Mounts = append(spec.Mounts, sandbox.Mount{Source: m.GetSource(), Target: m.GetTarget(), ReadOnly: m.GetReadOnly()})
	}
	// The sandbox outlives this call: only the provider's own timeout
	// and Destroy end it.
	sb, err := p.Create(context.WithoutCancel(ctx), spec)
	if err != nil {
		return nil, toStatus(err)
	}
	s.table.add(sb)
	return &pb.SandboxRef{Id: sb.ID()}, nil
}

// streamWriter sends output chunks; the mutex serializes stdout and
// stderr writers that run concurrently.
type streamWriter struct {
	mu   *sync.Mutex
	send func(b []byte) error
}

func (w streamWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for off := 0; off < len(b); off += chunkSize {
		end := min(off+chunkSize, len(b))
		if err := w.send(append([]byte(nil), b[off:end]...)); err != nil {
			return off, err
		}
	}
	return len(b), nil
}

func (s *sandboxServer) Exec(stream pb.SandboxProvider_ExecServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	start := first.GetStart()
	if start == nil {
		return status.Error(codes.InvalidArgument, "the first message must start the command")
	}
	sb, err := s.table.get(start.GetSandboxId())
	if err != nil {
		return err
	}
	var mu sync.Mutex
	req := sandbox.ExecRequest{
		Cmd: start.GetCmd(), Dir: start.GetDir(), Env: start.GetEnv(),
		Timeout: time.Duration(start.GetTimeoutMs()) * time.Millisecond,
		Stdout: streamWriter{&mu, func(b []byte) error {
			return stream.Send(&pb.ExecOutput{Msg: &pb.ExecOutput_Stdout{Stdout: b}})
		}},
		Stderr: streamWriter{&mu, func(b []byte) error {
			return stream.Send(&pb.ExecOutput{Msg: &pb.ExecOutput_Stderr{Stderr: b}})
		}},
	}
	if start.GetHasStdin() {
		pr, pw := io.Pipe()
		defer pr.Close() //nolint:errcheck // unblocks the copier
		req.Stdin = pr
		go copyStdin(stream, pw)
	}
	res, err := sb.Exec(stream.Context(), req)
	if err != nil {
		return toStatus(err)
	}
	mu.Lock()
	defer mu.Unlock()
	return stream.Send(&pb.ExecOutput{Msg: &pb.ExecOutput_Result{Result: &pb.ExecResult{
		ExitCode: int32(res.ExitCode), DurationMs: res.Duration.Milliseconds(), TimedOut: res.TimedOut, //nolint:gosec // exit codes fit
	}}})
}

func copyStdin(stream pb.SandboxProvider_ExecServer, pw *io.PipeWriter) {
	for {
		in, err := stream.Recv()
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if in.GetStdinEof() {
			_ = pw.Close()
			return
		}
		if _, err := pw.Write(in.GetStdin()); err != nil {
			return
		}
	}
}

func (s *sandboxServer) PutFiles(ctx context.Context, req *pb.PutFilesRequest) (*pb.Empty, error) {
	sb, err := s.table.get(req.GetSandboxId())
	if err != nil {
		return nil, err
	}
	files := make([]sandbox.File, 0, len(req.GetFiles()))
	for _, f := range req.GetFiles() {
		files = append(files, sandbox.File{Path: f.GetPath(), Mode: fs.FileMode(f.GetMode()), Data: f.GetData()})
	}
	return &pb.Empty{}, toStatus(sb.PutFiles(ctx, files))
}

func (s *sandboxServer) GetFiles(ctx context.Context, req *pb.GetFilesRequest) (*pb.GetFilesResponse, error) {
	sb, err := s.table.get(req.GetSandboxId())
	if err != nil {
		return nil, err
	}
	files, err := sb.GetFiles(ctx, req.GetPaths())
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.GetFilesResponse{Files: toPBFiles(files)}, nil
}

func toPBFiles(files []sandbox.File) []*pb.File {
	out := make([]*pb.File, 0, len(files))
	for _, f := range files {
		out = append(out, &pb.File{Path: f.Path, Mode: uint32(f.Mode), Data: f.Data})
	}
	return out
}

func fromPBFiles(files []*pb.File) []sandbox.File {
	out := make([]sandbox.File, 0, len(files))
	for _, f := range files {
		out = append(out, sandbox.File{Path: f.GetPath(), Mode: fs.FileMode(f.GetMode()), Data: f.GetData()})
	}
	return out
}

func (s *sandboxServer) Snapshot(ctx context.Context, req *pb.SandboxRef) (*pb.SnapshotResponse, error) {
	sb, err := s.table.get(req.GetId())
	if err != nil {
		return nil, err
	}
	ref, err := sb.Snapshot(ctx)
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.SnapshotResponse{Id: ref.ID}, nil
}

func (s *sandboxServer) Pause(ctx context.Context, req *pb.SandboxRef) (*pb.Empty, error) {
	sb, err := s.table.get(req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.Empty{}, toStatus(sb.Pause(ctx))
}

func (s *sandboxServer) Resume(ctx context.Context, req *pb.SandboxRef) (*pb.Empty, error) {
	sb, err := s.table.get(req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.Empty{}, toStatus(sb.Resume(ctx))
}

func (s *sandboxServer) Destroy(ctx context.Context, req *pb.SandboxRef) (*pb.Empty, error) {
	if s.gate == nil {
		return nil, status.Error(codes.PermissionDenied, "a harness cannot destroy its sandbox")
	}
	s.table.mu.Lock()
	e, ok := s.table.live[req.GetId()]
	done := s.table.destroyed[req.GetId()]
	s.table.mu.Unlock()
	if done {
		return &pb.Empty{}, nil
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "unknown sandbox %q", req.GetId())
	}
	if err := e.sb.Destroy(ctx); err != nil {
		return nil, toStatus(err)
	}
	s.table.mu.Lock()
	delete(s.table.live, req.GetId())
	s.table.destroyed[req.GetId()] = true
	s.table.mu.Unlock()
	return &pb.Empty{}, nil
}

// sandboxClient is sandbox.Provider over gRPC.
type sandboxClient struct {
	c    pb.SandboxProviderClient
	info sandbox.ProviderInfo
}

var _ sandbox.Provider = (*sandboxClient)(nil)

func (c *sandboxClient) init(ctx context.Context, cfg []byte) error {
	if _, err := c.c.Init(ctx, &pb.InitRequest{ConfigJson: cfg}); err != nil {
		return fromStatus(err)
	}
	i, err := c.c.Info(ctx, &pb.Empty{})
	if err != nil {
		return fromStatus(err)
	}
	c.info = sandbox.ProviderInfo{Name: i.GetName(), Isolation: sandbox.Isolation(i.GetIsolation()),
		Features: sandbox.Features{Snapshot: i.GetSnapshot(), Pause: i.GetPause(), EgressControl: i.GetEgressControl()}}
	return nil
}

func (c *sandboxClient) Info() sandbox.ProviderInfo { return c.info }

func (c *sandboxClient) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	req := &pb.CreateSandboxRequest{
		TemplateName: spec.Template.Name, TemplateImage: spec.Template.Image, TemplateDigest: spec.Template.Digest,
		Cpu: int32(spec.CPU), MemoryMb: int32(spec.MemoryMB), DiskMb: int32(spec.DiskMB), //nolint:gosec // sizes fit
		EgressAllow: spec.Egress.Allow, Env: spec.Env, Workdir: spec.Workdir, TimeoutMs: spec.Timeout.Milliseconds(),
	}
	for _, m := range spec.Mounts {
		req.Mounts = append(req.Mounts, &pb.Mount{Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	ref, err := c.c.Create(ctx, req)
	if err != nil {
		return nil, fromStatus(err)
	}
	return &remoteSandbox{c: c.c, id: ref.GetId()}, nil
}

// remoteSandbox is a sandbox.Sandbox that lives in another process.
type remoteSandbox struct {
	c  pb.SandboxProviderClient
	id string
}

var _ sandbox.Sandbox = (*remoteSandbox)(nil)

func (s *remoteSandbox) ID() string { return s.id }

func (s *remoteSandbox) Exec(ctx context.Context, req sandbox.ExecRequest) (sandbox.ExecResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := s.c.Exec(ctx)
	if err != nil {
		return sandbox.ExecResult{}, fromStatus(err)
	}
	start := &pb.ExecStart{SandboxId: s.id, Cmd: req.Cmd, Dir: req.Dir, Env: req.Env,
		TimeoutMs: req.Timeout.Milliseconds(), HasStdin: req.Stdin != nil}
	if err := stream.Send(&pb.ExecInput{Msg: &pb.ExecInput_Start{Start: start}}); err != nil {
		return sandbox.ExecResult{}, fromStatus(recvErr(stream, err))
	}
	if req.Stdin != nil {
		go sendStdin(stream, req.Stdin)
	} else if err := stream.CloseSend(); err != nil {
		return sandbox.ExecResult{}, fromStatus(err)
	}
	for {
		out, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("plugin ended the command without a result")
			}
			return sandbox.ExecResult{}, fromStatus(err)
		}
		switch m := out.GetMsg().(type) {
		case *pb.ExecOutput_Stdout:
			if req.Stdout != nil {
				_, _ = req.Stdout.Write(m.Stdout)
			}
		case *pb.ExecOutput_Stderr:
			if req.Stderr != nil {
				_, _ = req.Stderr.Write(m.Stderr)
			}
		case *pb.ExecOutput_Result:
			return sandbox.ExecResult{ExitCode: int(m.Result.GetExitCode()),
				Duration: time.Duration(m.Result.GetDurationMs()) * time.Millisecond, TimedOut: m.Result.GetTimedOut()}, nil
		}
	}
}

// recvErr returns the stream's real status when Send failed with io.EOF.
func recvErr(stream pb.SandboxProvider_ExecClient, err error) error {
	if errors.Is(err, io.EOF) {
		if _, rerr := stream.Recv(); rerr != nil {
			return rerr
		}
	}
	return err
}

func sendStdin(stream pb.SandboxProvider_ExecClient, r io.Reader) {
	buf := make([]byte, chunkSize)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if stream.Send(&pb.ExecInput{Msg: &pb.ExecInput_Stdin{Stdin: append([]byte(nil), buf[:n]...)}}) != nil {
				return
			}
		}
		if err != nil {
			_ = stream.Send(&pb.ExecInput{Msg: &pb.ExecInput_StdinEof{StdinEof: true}})
			_ = stream.CloseSend()
			return
		}
	}
}

func (s *remoteSandbox) PutFiles(ctx context.Context, files []sandbox.File) error {
	_, err := s.c.PutFiles(ctx, &pb.PutFilesRequest{SandboxId: s.id, Files: toPBFiles(files)})
	return fromStatus(err)
}

func (s *remoteSandbox) GetFiles(ctx context.Context, paths []string) ([]sandbox.File, error) {
	res, err := s.c.GetFiles(ctx, &pb.GetFilesRequest{SandboxId: s.id, Paths: paths})
	if err != nil {
		return nil, fromStatus(err)
	}
	return fromPBFiles(res.GetFiles()), nil
}

func (s *remoteSandbox) Snapshot(ctx context.Context) (sandbox.SnapshotRef, error) {
	res, err := s.c.Snapshot(ctx, &pb.SandboxRef{Id: s.id})
	if err != nil {
		return sandbox.SnapshotRef{}, fromStatus(err)
	}
	return sandbox.SnapshotRef{ID: res.GetId()}, nil
}

func (s *remoteSandbox) Pause(ctx context.Context) error {
	_, err := s.c.Pause(ctx, &pb.SandboxRef{Id: s.id})
	return fromStatus(err)
}

func (s *remoteSandbox) Resume(ctx context.Context) error {
	_, err := s.c.Resume(ctx, &pb.SandboxRef{Id: s.id})
	return fromStatus(err)
}

func (s *remoteSandbox) Destroy(ctx context.Context) error {
	_, err := s.c.Destroy(ctx, &pb.SandboxRef{Id: s.id})
	if err != nil {
		return fmt.Errorf("destroy sandbox %s: %w", s.id, fromStatus(err))
	}
	return nil
}
