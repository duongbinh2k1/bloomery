// Package evidence implements DSSE envelopes, in-toto statements, the three
// Bloomery predicates and offline verification of an evidence bundle
// (DESIGN §19). It depends only on pkg/ and the standard library, so other
// tools can verify bundles without the server.
package evidence

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// PayloadType is the DSSE payload type of in-toto statements.
const PayloadType = "application/vnd.in-toto+json"

// Envelope is a DSSE envelope. Payload and Sig are base64 in JSON
// (encoding/json does this for []byte).
type Envelope struct {
	PayloadType string      `json:"payloadType"`
	Payload     []byte      `json:"payload"`
	Signatures  []Signature `json:"signatures"`
}

// Signature is one DSSE signature.
type Signature struct {
	KeyID string `json:"keyid"`
	Sig   []byte `json:"sig"`
}

// PAE is the DSSE pre-authentication encoding:
// "DSSEv1" SP LEN(type) SP type SP LEN(body) SP body.
func PAE(payloadType string, body []byte) []byte {
	b := make([]byte, 0, len(payloadType)+len(body)+32)
	b = append(b, "DSSEv1 "...)
	b = strconv.AppendInt(b, int64(len(payloadType)), 10)
	b = append(b, ' ')
	b = append(b, payloadType...)
	b = append(b, ' ')
	b = strconv.AppendInt(b, int64(len(body)), 10)
	b = append(b, ' ')
	return append(b, body...)
}

// Signer is what Sign needs; pkg/plugin/signer.Signer satisfies it.
type Signer interface {
	KeyID() string
	Sign(ctx context.Context, payload []byte) ([]byte, error)
}

// Sign wraps body in an envelope signed by s.
func Sign(ctx context.Context, s Signer, payloadType string, body []byte) (Envelope, error) {
	sig, err := s.Sign(ctx, PAE(payloadType, body))
	if err != nil {
		return Envelope{}, fmt.Errorf("sign envelope: %w", err)
	}
	return Envelope{PayloadType: payloadType, Payload: body, Signatures: []Signature{{KeyID: s.KeyID(), Sig: sig}}}, nil
}

// SignStatement encodes st and signs it as an in-toto envelope.
func SignStatement(ctx context.Context, s Signer, st Statement) (Envelope, error) {
	body, err := json.Marshal(st)
	if err != nil {
		return Envelope{}, fmt.Errorf("encode statement: %w", err)
	}
	return Sign(ctx, s, PayloadType, body)
}

// Digest is the lowercase hex sha256 of the envelope's payload: what the
// next link of the chain names as its subject. Signatures are not part of
// it, so re-signing does not change the chain.
func (e Envelope) Digest() string {
	sum := sha256.Sum256(e.Payload)
	return hex.EncodeToString(sum[:])
}

// ErrNoSignature means no signature of the envelope is by a trusted key.
var ErrNoSignature = errors.New("no signature by a trusted key")

// VerifySignature checks that at least one signature is valid for a key in
// keys (keyid → public key) and returns that key id.
func (e Envelope) VerifySignature(keys map[string]crypto.PublicKey) (string, error) {
	if len(e.Signatures) == 0 {
		return "", errors.New("envelope has no signatures")
	}
	msg := PAE(e.PayloadType, e.Payload)
	var bad error
	for _, s := range e.Signatures {
		pub, ok := keys[s.KeyID]
		if !ok {
			continue
		}
		if verifySig(pub, msg, s.Sig) {
			return s.KeyID, nil
		}
		bad = fmt.Errorf("signature by key %s is invalid", s.KeyID)
	}
	if bad != nil {
		return "", bad
	}
	return "", ErrNoSignature
}

func verifySig(pub crypto.PublicKey, msg, sig []byte) bool {
	switch k := pub.(type) {
	case ed25519.PublicKey:
		return ed25519.Verify(k, msg, sig)
	case *ecdsa.PublicKey:
		sum := sha256.Sum256(msg)
		return ecdsa.VerifyASN1(k, sum[:], sig)
	}
	return false
}

// KeyID is the lowercase hex sha256 of the PKIX DER public key (§19.1).
func KeyID(pub crypto.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fmt.Errorf("marshal public key: %w", err)
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}
