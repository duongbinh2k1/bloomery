package grpcadapter

import (
	"context"
	"crypto"
	"crypto/x509"
	"fmt"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
)

type signerPlugin struct {
	grpcOnly
	factory plugin.Factory[signer.Signer]
}

func (p *signerPlugin) GRPCServer(_ *goplugin.GRPCBroker, s *grpc.Server) error {
	pb.RegisterSignerServer(s, &signerServer{gate: &initGate[signer.Signer]{factory: p.factory}})
	return nil
}

func (p *signerPlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return &signerClient{c: pb.NewSignerClient(c)}, nil
}

type signerServer struct {
	pb.UnimplementedSignerServer
	gate *initGate[signer.Signer]
}

func (s *signerServer) Init(ctx context.Context, req *pb.InitRequest) (*pb.InitResponse, error) {
	return s.gate.init(ctx, req)
}

func (s *signerServer) PublicKey(context.Context, *pb.Empty) (*pb.PublicKeyResponse, error) {
	sg, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(sg.PublicKey())
	if err != nil {
		return nil, toStatus(fmt.Errorf("marshal public key: %w", err))
	}
	return &pb.PublicKeyResponse{KeyId: sg.KeyID(), PkixDer: der}, nil
}

func (s *signerServer) Sign(ctx context.Context, req *pb.SignRequest) (*pb.SignResponse, error) {
	sg, err := s.gate.get()
	if err != nil {
		return nil, err
	}
	sig, err := sg.Sign(ctx, req.GetPayload())
	if err != nil {
		return nil, toStatus(err)
	}
	return &pb.SignResponse{Signature: sig}, nil
}

// signerClient is signer.Signer over gRPC. The key is read once at Init.
type signerClient struct {
	c     pb.SignerClient
	keyID string
	pub   crypto.PublicKey
}

var _ signer.Signer = (*signerClient)(nil)

func (c *signerClient) init(ctx context.Context, cfg []byte) error {
	if _, err := c.c.Init(ctx, &pb.InitRequest{ConfigJson: cfg}); err != nil {
		return fromStatus(err)
	}
	res, err := c.c.PublicKey(ctx, &pb.Empty{})
	if err != nil {
		return fromStatus(err)
	}
	pub, err := x509.ParsePKIXPublicKey(res.GetPkixDer())
	if err != nil {
		return fmt.Errorf("plugin public key: %w", err)
	}
	id, err := signer.KeyIDOf(pub)
	if err != nil {
		return err
	}
	if id != res.GetKeyId() {
		return fmt.Errorf("plugin key id %q does not match its public key (%s)", res.GetKeyId(), id)
	}
	c.keyID, c.pub = id, pub
	return nil
}

func (c *signerClient) KeyID() string               { return c.keyID }
func (c *signerClient) PublicKey() crypto.PublicKey { return c.pub }

func (c *signerClient) Sign(ctx context.Context, payload []byte) ([]byte, error) {
	res, err := c.c.Sign(ctx, &pb.SignRequest{Payload: payload})
	if err != nil {
		return nil, fromStatus(err)
	}
	return res.GetSignature(), nil
}
