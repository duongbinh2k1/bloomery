// Package signer is the conformance suite for signer.Signer (DESIGN §23.4).
package signer

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
)

// Run checks s against the signer contract.
func Run(t *testing.T, s signer.Signer) {
	t.Helper()
	id, err := signer.KeyIDOf(s.PublicKey())
	require.NoError(t, err)
	require.Equal(t, id, s.KeyID(), "KeyID is KeyIDOf(PublicKey())")
	require.Len(t, id, 64)

	for _, payload := range [][]byte{[]byte("DSSEv1 28 application/vnd.in-toto+json 2 {}"), {}, make([]byte, 1<<20)} {
		sig, err := s.Sign(t.Context(), payload)
		require.NoError(t, err)
		require.True(t, verify(t, s, payload, sig), "signature verifies with PublicKey()")
		require.False(t, verify(t, s, append(append([]byte{}, payload...), 'x'), sig), "a changed payload fails")
	}
}

func verify(t *testing.T, s signer.Signer, payload, sig []byte) bool {
	t.Helper()
	switch pub := s.PublicKey().(type) {
	case ed25519.PublicKey:
		return ed25519.Verify(pub, payload, sig)
	case *ecdsa.PublicKey:
		sum := sha256.Sum256(payload)
		return ecdsa.VerifyASN1(pub, sum[:], sig)
	default:
		t.Fatalf("conformance: unsupported public key type %T", pub)
		return false
	}
}
