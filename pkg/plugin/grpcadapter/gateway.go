package grpcadapter

import (
	"context"
	"time"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

type gatewayPlugin struct {
	grpcOnly
	factory plugin.Factory[gateway.Gateway]
}

func (p *gatewayPlugin) GRPCServer(_ *goplugin.GRPCBroker, s *grpc.Server) error {
	pb.RegisterGatewayServer(s, &gatewayServer{gate: &initGate[gateway.Gateway]{factory: p.factory}})
	return nil
}

func (p *gatewayPlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return &gatewayClient{c: pb.NewGatewayClient(c)}, nil
}

type gatewayServer struct {
	pb.UnimplementedGatewayServer
	gate *initGate[gateway.Gateway]
}

func (s *gatewayServer) Init(ctx context.Context, req *pb.InitRequest) (*pb.InitResponse, error) {
	return s.gate.init(ctx, req)
}

func (s *gatewayServer) Info(context.Context, *pb.Empty) (*pb.GatewayInfo, error) {
	g, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	i := g.Info()
	return &pb.GatewayInfo{Name: i.Name, AuthoritativeUsage: i.AuthoritativeUsage, UsageDelayMs: i.UsageDelay.Milliseconds()}, nil
}

func (s *gatewayServer) IssueKey(ctx context.Context, req *pb.IssueKeyRequest) (*pb.GatewayKey, error) {
	g, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	k, err := g.IssueKey(ctx, gateway.KeyRequest{TaskID: req.GetTaskId(), RunID: req.GetRunId(),
		MaxBudgetUSD: req.GetMaxBudgetUsd(), Models: req.GetModels(), TTL: time.Duration(req.GetTtlMs()) * time.Millisecond})
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.GatewayKey{Id: k.ID, Value: k.Value, BaseUrl: k.BaseURL, ExpiresAtUnixMs: unixMs(k.ExpiresAt),
		Providers: k.Providers}, nil
}

func (s *gatewayServer) Usage(ctx context.Context, req *pb.KeyRef) (*pb.GatewayUsage, error) {
	g, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	u, err := g.Usage(ctx, req.GetId())
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.GatewayUsage{SpendUsd: u.SpendUSD, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}, nil
}

func (s *gatewayServer) RevokeKey(ctx context.Context, req *pb.KeyRef) (*pb.Empty, error) {
	g, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	return &pb.Empty{}, toStatus(g.RevokeKey(ctx, req.GetId()))
}

// gatewayClient is gateway.Gateway over gRPC.
type gatewayClient struct {
	c    pb.GatewayClient
	info gateway.Info
}

var _ gateway.Gateway = (*gatewayClient)(nil)

func (c *gatewayClient) init(ctx context.Context, cfg []byte) error {
	if _, err := c.c.Init(ctx, &pb.InitRequest{ConfigJson: cfg}); err != nil {
		return fromStatus(err)
	}
	i, err := c.c.Info(ctx, &pb.Empty{})
	if err != nil {
		return fromStatus(err)
	}
	c.info = gateway.Info{Name: i.GetName(), AuthoritativeUsage: i.GetAuthoritativeUsage(),
		UsageDelay: time.Duration(i.GetUsageDelayMs()) * time.Millisecond}
	return nil
}

func (c *gatewayClient) Info() gateway.Info { return c.info }

func (c *gatewayClient) IssueKey(ctx context.Context, req gateway.KeyRequest) (gateway.Key, error) {
	k, err := c.c.IssueKey(ctx, &pb.IssueKeyRequest{TaskId: req.TaskID, RunId: req.RunID, MaxBudgetUsd: req.MaxBudgetUSD,
		Models: req.Models, TtlMs: req.TTL.Milliseconds()})
	if err != nil {
		return gateway.Key{}, fromStatus(err)
	}
	return gateway.Key{ID: k.GetId(), Value: k.GetValue(), BaseURL: k.GetBaseUrl(), ExpiresAt: fromUnixMs(k.GetExpiresAtUnixMs()),
		Providers: k.GetProviders()}, nil
}

func (c *gatewayClient) Usage(ctx context.Context, keyID string) (gateway.Usage, error) {
	u, err := c.c.Usage(ctx, &pb.KeyRef{Id: keyID})
	if err != nil {
		return gateway.Usage{}, fromStatus(err)
	}
	return gateway.Usage{SpendUSD: u.GetSpendUsd(), InputTokens: u.GetInputTokens(), OutputTokens: u.GetOutputTokens()}, nil
}

func (c *gatewayClient) RevokeKey(ctx context.Context, keyID string) error {
	_, err := c.c.RevokeKey(ctx, &pb.KeyRef{Id: keyID})
	return fromStatus(err)
}

// unixMs encodes a time; the zero time is 0.
func unixMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromUnixMs(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
