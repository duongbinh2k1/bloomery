package grpcadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// maxWebhookBytes bounds a webhook body forwarded to a plugin.
const maxWebhookBytes = 4 << 20

type scmPlugin struct {
	grpcOnly
	factory plugin.Factory[scm.Provider]
}

func (p *scmPlugin) GRPCServer(_ *goplugin.GRPCBroker, s *grpc.Server) error {
	pb.RegisterSCMProviderServer(s, &scmServer{gate: &initGate[scm.Provider]{factory: p.factory}})
	return nil
}

func (p *scmPlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return &scmClient{c: pb.NewSCMProviderClient(c)}, nil
}

type scmServer struct {
	pb.UnimplementedSCMProviderServer
	gate *initGate[scm.Provider]
}

func repoFrom(r *pb.RepoRef) scm.RepoRef {
	return scm.RepoRef{Provider: r.GetProvider(), URL: r.GetUrl()}
}
func repoTo(r scm.RepoRef) *pb.RepoRef { return &pb.RepoRef{Provider: r.Provider, Url: r.URL} }

func (s *scmServer) Init(ctx context.Context, req *pb.InitRequest) (*pb.InitResponse, error) {
	return s.gate.init(ctx, req)
}

func (s *scmServer) Info(context.Context, *pb.Empty) (*pb.SCMInfo, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	i := p.Info()
	return &pb.SCMInfo{Name: i.Name, BranchScopedTokens: i.BranchScopedTokens}, nil
}

func (s *scmServer) IssueToken(ctx context.Context, req *pb.IssueTokenRequest) (*pb.SCMToken, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	t, err := p.IssueToken(ctx, repoFrom(req.GetRepo()), scm.TokenScope{PushPrefix: req.GetPushPrefix(),
		TTL: time.Duration(req.GetTtlMs()) * time.Millisecond})
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.SCMToken{Value: t.Value, ExpiresAtUnixMs: unixMs(t.ExpiresAt), GitUser: t.GitUser, Id: t.ID}, nil
}

func (s *scmServer) RevokeToken(ctx context.Context, req *pb.RevokeTokenRequest) (*pb.Empty, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	return &pb.Empty{}, toStatus(p.RevokeToken(ctx, repoFrom(req.GetRepo()), req.GetTokenId()))
}

func (s *scmServer) OpenMergeRequest(ctx context.Context, req *pb.OpenMergeRequestRequest) (*pb.MergeRequest, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	mr, err := p.OpenMergeRequest(ctx, scm.MRRequest{Repo: repoFrom(req.GetRepo()), SourceBranch: req.GetSourceBranch(),
		TargetBranch: req.GetTargetBranch(), Title: req.GetTitle(), Description: req.GetDescription(),
		IdempotencyKey: req.GetIdempotencyKey()})
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.MergeRequest{Id: mr.ID, Url: mr.URL, SourceSha: mr.SourceSHA}, nil
}

func (s *scmServer) CommentMergeRequest(ctx context.Context, req *pb.CommentMergeRequestRequest) (*pb.Empty, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	return &pb.Empty{}, toStatus(p.CommentMergeRequest(ctx, scm.MRRef{Repo: repoFrom(req.GetRepo()), ID: req.GetId()}, req.GetBody()))
}

func (s *scmServer) CommentIssue(ctx context.Context, req *pb.CommentIssueRequest) (*pb.Empty, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	return &pb.Empty{}, toStatus(p.CommentIssue(ctx, repoFrom(req.GetRepo()), req.GetNumber(), req.GetBody()))
}

func (s *scmServer) GetBranchHead(ctx context.Context, req *pb.GetBranchHeadRequest) (*pb.GetBranchHeadResponse, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	sha, err := p.GetBranchHead(ctx, repoFrom(req.GetRepo()), req.GetBranch())
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.GetBranchHeadResponse{Sha: sha}, nil
}

func (s *scmServer) SetCommitStatus(ctx context.Context, req *pb.SetCommitStatusRequest) (*pb.Empty, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	return &pb.Empty{}, toStatus(p.SetCommitStatus(ctx, repoFrom(req.GetRepo()), scm.CommitStatus{SHA: req.GetSha(), Ref: req.GetRef(),
		Name: req.GetName(), State: req.GetState(), Title: req.GetTitle(), Summary: req.GetSummary(), DetailsURL: req.GetDetailsUrl(),
		ExternalID: req.GetExternalId()}))
}

func (s *scmServer) VerifyInboundWebhook(ctx context.Context, req *pb.InboundWebhook) (*pb.InboundEvent, error) {
	p, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, req.GetMethod(), req.GetUrl(), bytes.NewReader(req.GetBody()))
	if err != nil {
		return nil, toStatus(fmt.Errorf("rebuild webhook request: %w", err))
	}
	for _, h := range req.GetHeaders() {
		r.Header[h.GetName()] = h.GetValues()
	}
	ev, err := p.VerifyInboundWebhook(r)
	if err != nil {
		return nil, toStatus(err)
	}
	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return nil, toStatus(fmt.Errorf("encode payload: %w", err))
	}
	return &pb.InboundEvent{Signal: ev.Signal, Branch: ev.Branch, PayloadJson: payload, MergedMr: ev.MergedMR, DeliveryId: ev.DeliveryID,
		Issue: issueTo(ev.Issue)}, nil
}

// scmClient is scm.Provider over gRPC.
type scmClient struct {
	c    pb.SCMProviderClient
	info scm.Info
}

var _ scm.Provider = (*scmClient)(nil)

func (c *scmClient) init(ctx context.Context, cfg []byte) error {
	if _, err := c.c.Init(ctx, &pb.InitRequest{ConfigJson: cfg}); err != nil {
		return fromStatus(err)
	}
	i, err := c.c.Info(ctx, &pb.Empty{})
	if err != nil {
		return fromStatus(err)
	}
	c.info = scm.Info{Name: i.GetName(), BranchScopedTokens: i.GetBranchScopedTokens()}
	return nil
}

func (c *scmClient) Info() scm.Info { return c.info }

func (c *scmClient) IssueToken(ctx context.Context, repo scm.RepoRef, scope scm.TokenScope) (scm.Token, error) {
	t, err := c.c.IssueToken(ctx, &pb.IssueTokenRequest{Repo: repoTo(repo), PushPrefix: scope.PushPrefix, TtlMs: scope.TTL.Milliseconds()})
	if err != nil {
		return scm.Token{}, fromStatus(err)
	}
	return scm.Token{Value: t.GetValue(), ExpiresAt: fromUnixMs(t.GetExpiresAtUnixMs()), GitUser: t.GetGitUser(), ID: t.GetId()}, nil
}

// RevokeToken implements scm.Provider (ADR 0070). A plugin built before it
// returns no token ids, so it is not asked; if it is, its plain
// Unimplemented is ErrNotSupported.
func (c *scmClient) RevokeToken(ctx context.Context, repo scm.RepoRef, tokenID string) error {
	if tokenID == "" {
		return nil
	}
	_, err := c.c.RevokeToken(ctx, &pb.RevokeTokenRequest{Repo: repoTo(repo), TokenId: tokenID})
	return unimplementedAsNotSupported(err)
}

func (c *scmClient) OpenMergeRequest(ctx context.Context, req scm.MRRequest) (scm.MR, error) {
	mr, err := c.c.OpenMergeRequest(ctx, &pb.OpenMergeRequestRequest{Repo: repoTo(req.Repo), SourceBranch: req.SourceBranch,
		TargetBranch: req.TargetBranch, Title: req.Title, Description: req.Description, IdempotencyKey: req.IdempotencyKey})
	if err != nil {
		return scm.MR{}, fromStatus(err)
	}
	return scm.MR{ID: mr.GetId(), URL: mr.GetUrl(), SourceSHA: mr.GetSourceSha()}, nil
}

func (c *scmClient) CommentMergeRequest(ctx context.Context, mr scm.MRRef, body string) error {
	_, err := c.c.CommentMergeRequest(ctx, &pb.CommentMergeRequestRequest{Repo: repoTo(mr.Repo), Id: mr.ID, Body: body})
	return fromStatus(err)
}

func (c *scmClient) CommentIssue(ctx context.Context, repo scm.RepoRef, number, body string) error {
	_, err := c.c.CommentIssue(ctx, &pb.CommentIssueRequest{Repo: repoTo(repo), Number: number, Body: body})
	return fromStatus(err)
}

func (c *scmClient) GetBranchHead(ctx context.Context, repo scm.RepoRef, branch string) (string, error) {
	res, err := c.c.GetBranchHead(ctx, &pb.GetBranchHeadRequest{Repo: repoTo(repo), Branch: branch})
	if err != nil {
		return "", fromStatus(err)
	}
	return res.GetSha(), nil
}

// SetCommitStatus implements scm.Provider. A plugin built before ADR 0060
// has no such method: its plain Unimplemented is ErrNotSupported.
func (c *scmClient) SetCommitStatus(ctx context.Context, repo scm.RepoRef, st scm.CommitStatus) error {
	_, err := c.c.SetCommitStatus(ctx, &pb.SetCommitStatusRequest{Repo: repoTo(repo), Sha: st.SHA, Ref: st.Ref, Name: st.Name,
		State: st.State, Title: st.Title, Summary: st.Summary, DetailsUrl: st.DetailsURL, ExternalId: st.ExternalID})
	return unimplementedAsNotSupported(err)
}

// unimplementedAsNotSupported reads the plain Unimplemented of a plugin
// built before a method existed as scm.ErrNotSupported; a sentinel sent
// with a reason keeps its own meaning.
func unimplementedAsNotSupported(err error) error {
	if s, ok := status.FromError(err); ok && s.Code() == codes.Unimplemented && !strings.HasPrefix(s.Message(), reasonPrefix) {
		return fmt.Errorf("plugin: %s: %w", s.Message(), scm.ErrNotSupported)
	}
	return fromStatus(err)
}

// VerifyInboundWebhook forwards the request; its body is read (at most
// 4 MiB) and replaced so the caller can read it again.
func (c *scmClient) VerifyInboundWebhook(r *http.Request) (scm.InboundEvent, error) {
	var body []byte
	if r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBytes+1))
		if err != nil {
			return scm.InboundEvent{}, fmt.Errorf("read webhook: %w", err)
		}
		if len(b) > maxWebhookBytes {
			return scm.InboundEvent{}, fmt.Errorf("webhook body over %d bytes", maxWebhookBytes)
		}
		body = b
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	req := &pb.InboundWebhook{Method: r.Method, Url: r.URL.String(), Body: body}
	for name, values := range r.Header {
		req.Headers = append(req.Headers, &pb.Header{Name: name, Values: values})
	}
	ev, err := c.c.VerifyInboundWebhook(r.Context(), req)
	if err != nil {
		return scm.InboundEvent{}, fromStatus(err)
	}
	out := scm.InboundEvent{Signal: ev.GetSignal(), Branch: ev.GetBranch(), MergedMR: ev.GetMergedMr(), DeliveryID: ev.GetDeliveryId(),
		Issue: issueFrom(ev.GetIssue())}
	if len(ev.GetPayloadJson()) > 0 {
		if err := json.Unmarshal(ev.GetPayloadJson(), &out.Payload); err != nil {
			return scm.InboundEvent{}, fmt.Errorf("plugin payload: %w", err)
		}
	}
	return out, nil
}

func issueTo(i *scm.IssueEvent) *pb.IssueEvent {
	if i == nil {
		return nil
	}
	out := &pb.IssueEvent{Kind: i.Kind, Sender: i.Sender, SenderIsBot: i.SenderIsBot, Number: i.Number, Title: i.Title,
		Body: i.Body, Url: i.URL, Author: i.Author, Labels: i.Labels, AddedLabels: i.AddedLabels, Comment: i.Comment}
	if len(i.AddedLabels) == 1 { // hosts built before ADR 0056 read only label
		out.Label = i.AddedLabels[0]
	}
	return out
}

func issueFrom(i *pb.IssueEvent) *scm.IssueEvent {
	if i == nil {
		return nil
	}
	added := i.GetAddedLabels()
	if len(added) == 0 && i.GetLabel() != "" { // a plugin built before ADR 0056
		added = []string{i.GetLabel()}
	}
	return &scm.IssueEvent{Kind: i.GetKind(), Sender: i.GetSender(), SenderIsBot: i.GetSenderIsBot(), Number: i.GetNumber(),
		Title: i.GetTitle(), Body: i.GetBody(), URL: i.GetUrl(), Author: i.GetAuthor(), Labels: i.GetLabels(),
		AddedLabels: added, Comment: i.GetComment()}
}
