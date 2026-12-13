package grpcadapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// A harness runs inside a sandbox the host owns. The host serves that
// sandbox back to the plugin on a go-plugin broker connection for the
// duration of each call; the plugin can run commands and move files but
// cannot destroy it.

type harnessPlugin struct {
	grpcOnly
	factory plugin.Factory[harness.Harness]
}

func (p *harnessPlugin) GRPCServer(b *goplugin.GRPCBroker, s *grpc.Server) error {
	pb.RegisterHarnessServer(s, &harnessServer{gate: &initGate[harness.Harness]{factory: p.factory}, broker: b,
		conns: map[uint32]*grpc.ClientConn{}})
	return nil
}

func (p *harnessPlugin) GRPCClient(_ context.Context, b *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return &harnessClient{c: pb.NewHarnessClient(c), broker: b}, nil
}

type harnessServer struct {
	pb.UnimplementedHarnessServer
	gate   *initGate[harness.Harness]
	broker *goplugin.GRPCBroker

	mu    sync.Mutex
	conns map[uint32]*grpc.ClientConn
}

func (s *harnessServer) sandbox(ref *pb.HarnessSandbox) (sandbox.Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, ok := s.conns[ref.GetBrokerId()]
	if !ok {
		c, err := s.broker.Dial(ref.GetBrokerId())
		if err != nil {
			return nil, toStatus(fmt.Errorf("dial host sandbox: %w", err))
		}
		s.conns[ref.GetBrokerId()], conn = c, c
	}
	return &remoteSandbox{c: pb.NewSandboxProviderClient(conn), id: ref.GetSandboxId()}, nil
}

func (s *harnessServer) Init(ctx context.Context, req *pb.InitRequest) (*pb.InitResponse, error) {
	return s.gate.init(ctx, req)
}

func (s *harnessServer) Info(context.Context, *pb.Empty) (*pb.HarnessInfo, error) {
	h, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	i := h.Info()
	return &pb.HarnessInfo{Name: i.Name, Version: i.Version, SupportsResume: i.SupportsResume,
		SupportsMcp: i.SupportsMCP, SupportsSkills: i.SupportsSkills}, nil
}

func (s *harnessServer) Prepare(ctx context.Context, req *pb.PrepareRequest) (*pb.Empty, error) {
	h, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	sb, err := s.sandbox(req.GetSandbox())
	if err != nil {
		return nil, err
	}
	cfg := harness.Config{Model: req.GetModel(), MaxTurns: int(req.GetMaxTurns()), AllowedTools: req.GetAllowedTools(),
		GatewayURL: req.GetGatewayUrl(), VirtualKey: req.GetVirtualKey()}
	if raw := req.GetOutputsSchemaJson(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg.OutputsSchema); err != nil {
			return nil, toStatus(fmt.Errorf("outputs schema: %w", err))
		}
	}
	for _, sk := range req.GetSkills() {
		cfg.Skills = append(cfg.Skills, harness.Skill{Name: sk.GetName(), Digest: sk.GetDigest(), Files: fromPBFiles(sk.GetFiles())})
	}
	for _, m := range req.GetMcpServers() {
		cfg.MCPServers = append(cfg.MCPServers, harness.MCPServer{Name: m.GetName(), Command: m.GetCommand(), URL: m.GetUrl(), Env: m.GetEnv()})
	}
	return &pb.Empty{}, toStatus(h.Prepare(ctx, sb, cfg))
}

func (s *harnessServer) Run(req *pb.HarnessRunRequest, stream pb.Harness_RunServer) error {
	return s.run(req, stream, false)
}

func (s *harnessServer) Resume(req *pb.HarnessRunRequest, stream pb.Harness_ResumeServer) error {
	return s.run(req, stream, true)
}

func (s *harnessServer) run(req *pb.HarnessRunRequest, stream grpc.ServerStreamingServer[pb.HarnessOutput], resume bool) error {
	h, err := s.gate.get()
	if err != nil {
		return err
	}
	sb, err := s.sandbox(req.GetSandbox())
	if err != nil {
		return err
	}
	var mu sync.Mutex
	rr := harness.RunRequest{Prompt: req.GetPrompt(), SystemPrompt: req.GetSystemPrompt(), TaskID: req.GetTaskId(),
		NodeKey: req.GetNodeKey(), Env: req.GetEnv(),
		Stdout: streamWriter{&mu, func(b []byte) error {
			return stream.Send(&pb.HarnessOutput{Msg: &pb.HarnessOutput_Stdout{Stdout: b}})
		}},
		Stderr: streamWriter{&mu, func(b []byte) error {
			return stream.Send(&pb.HarnessOutput{Msg: &pb.HarnessOutput_Stderr{Stderr: b}})
		}},
	}
	var res harness.RunResult
	if resume {
		res, err = h.Resume(stream.Context(), sb, req.GetSessionId(), rr)
	} else {
		res, err = h.Run(stream.Context(), sb, rr)
	}
	if err != nil {
		return toStatus(err)
	}
	outputs, err := json.Marshal(res.Outputs)
	if err != nil {
		return toStatus(fmt.Errorf("encode outputs: %w", err))
	}
	mu.Lock()
	defer mu.Unlock()
	return stream.Send(&pb.HarnessOutput{Msg: &pb.HarnessOutput_Result{Result: &pb.HarnessResult{
		ExitCode: int32(res.ExitCode), SessionId: res.SessionID, InputTokens: res.Usage.InputTokens, //nolint:gosec // exit codes fit
		OutputTokens: res.Usage.OutputTokens, CostUsd: res.Usage.CostUSD, OutputsJson: outputs, TranscriptRef: res.TranscriptRef,
		BudgetExceeded: res.BudgetExceeded,
	}}})
}

// harnessClient is harness.Harness over gRPC.
type harnessClient struct {
	c      pb.HarnessClient
	broker *goplugin.GRPCBroker
	info   harness.Info

	once     sync.Once
	brokerID uint32
	table    *sandboxTable
}

var _ harness.Harness = (*harnessClient)(nil)

func (c *harnessClient) init(ctx context.Context, cfg []byte) error {
	if _, err := c.c.Init(ctx, &pb.InitRequest{ConfigJson: cfg}); err != nil {
		return fromStatus(err)
	}
	i, err := c.c.Info(ctx, &pb.Empty{})
	if err != nil {
		return fromStatus(err)
	}
	c.info = harness.Info{Name: i.GetName(), Version: i.GetVersion(), SupportsResume: i.GetSupportsResume(),
		SupportsMCP: i.GetSupportsMcp(), SupportsSkills: i.GetSupportsSkills()}
	return nil
}

func (c *harnessClient) Info() harness.Info { return c.info }

// lend serves sb to the plugin until the returned func is called.
func (c *harnessClient) lend(sb sandbox.Sandbox) (*pb.HarnessSandbox, func()) {
	c.once.Do(func() {
		c.table = newSandboxTable()
		c.brokerID = c.broker.NextId()
		go c.broker.AcceptAndServe(c.brokerID, func(opts []grpc.ServerOption) *grpc.Server {
			s := grpc.NewServer(opts...)
			pb.RegisterSandboxProviderServer(s, &sandboxServer{table: c.table})
			return s
		})
	})
	c.table.add(sb)
	return &pb.HarnessSandbox{BrokerId: c.brokerID, SandboxId: sb.ID()}, func() { c.table.release(sb.ID()) }
}

func (c *harnessClient) Prepare(ctx context.Context, sb sandbox.Sandbox, cfg harness.Config) error {
	ref, done := c.lend(sb)
	defer done()
	req := &pb.PrepareRequest{Sandbox: ref, Model: cfg.Model, MaxTurns: int32(cfg.MaxTurns), AllowedTools: cfg.AllowedTools, //nolint:gosec // turn counts fit
		GatewayUrl: cfg.GatewayURL, VirtualKey: cfg.VirtualKey}
	if cfg.OutputsSchema != nil {
		raw, err := json.Marshal(cfg.OutputsSchema)
		if err != nil {
			return fmt.Errorf("harness: outputs schema: %w", err)
		}
		req.OutputsSchemaJson = raw
	}
	for _, sk := range cfg.Skills {
		req.Skills = append(req.Skills, &pb.Skill{Name: sk.Name, Digest: sk.Digest, Files: toPBFiles(sk.Files)})
	}
	for _, m := range cfg.MCPServers {
		req.McpServers = append(req.McpServers, &pb.MCPServer{Name: m.Name, Command: m.Command, Url: m.URL, Env: m.Env})
	}
	_, err := c.c.Prepare(ctx, req)
	return fromStatus(err)
}

func (c *harnessClient) Run(ctx context.Context, sb sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	return c.run(ctx, sb, "", req, false)
}

func (c *harnessClient) Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	return c.run(ctx, sb, sessionID, req, true)
}

func (c *harnessClient) run(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest, resume bool) (harness.RunResult, error) {
	ref, done := c.lend(sb)
	defer done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	in := &pb.HarnessRunRequest{Sandbox: ref, SessionId: sessionID, Prompt: req.Prompt, SystemPrompt: req.SystemPrompt,
		TaskId: req.TaskID, NodeKey: req.NodeKey, Env: req.Env}
	var (
		stream grpc.ServerStreamingClient[pb.HarnessOutput]
		err    error
	)
	if resume {
		stream, err = c.c.Resume(ctx, in)
	} else {
		stream, err = c.c.Run(ctx, in)
	}
	if err != nil {
		return harness.RunResult{}, fromStatus(err)
	}
	for {
		out, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("plugin ended the run without a result")
			}
			return harness.RunResult{}, fromStatus(err)
		}
		switch m := out.GetMsg().(type) {
		case *pb.HarnessOutput_Stdout:
			if req.Stdout != nil {
				_, _ = req.Stdout.Write(m.Stdout)
			}
		case *pb.HarnessOutput_Stderr:
			if req.Stderr != nil {
				_, _ = req.Stderr.Write(m.Stderr)
			}
		case *pb.HarnessOutput_Result:
			r := m.Result
			res := harness.RunResult{ExitCode: int(r.GetExitCode()), SessionID: r.GetSessionId(), TranscriptRef: r.GetTranscriptRef(),
				BudgetExceeded: r.GetBudgetExceeded(),
				Usage:          harness.Usage{InputTokens: r.GetInputTokens(), OutputTokens: r.GetOutputTokens(), CostUSD: r.GetCostUsd()}}
			if len(r.GetOutputsJson()) > 0 {
				if err := json.Unmarshal(r.GetOutputsJson(), &res.Outputs); err != nil {
					return harness.RunResult{}, fmt.Errorf("plugin outputs: %w", err)
				}
			}
			return res, nil
		}
	}
}
