// Package signer defines the Signer plugin interface (DESIGN §19.3).
package signer

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"fmt"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Signer signs attestation payloads. The key never leaves the signer.
type Signer interface {
	// KeyID is KeyIDOf(PublicKey()).
	KeyID() string
	PublicKey() crypto.PublicKey
	Sign(ctx context.Context, payload []byte) ([]byte, error)
}

// KeyIDOf is the lowercase hex sha256 of the public key in PKIX DER form
// (DESIGN §19.1).
func KeyIDOf(pub crypto.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fmt.Errorf("marshal public key: %w", err)
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}

// Builtins is the registry of builtin signers.
var Builtins = plugin.NewRegistry[Signer]("signer")
