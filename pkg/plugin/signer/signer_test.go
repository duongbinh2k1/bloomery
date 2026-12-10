package signer

import (
	"crypto/ed25519"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKeyIDOf(t *testing.T) {
	pub := ed25519.PublicKey(make([]byte, ed25519.PublicKeySize))
	id, err := KeyIDOf(pub)
	require.NoError(t, err)
	// sha256 of the PKIX DER encoding of the all-zero Ed25519 key.
	require.Len(t, id, 64)
	again, err := KeyIDOf(pub)
	require.NoError(t, err)
	require.Equal(t, id, again)
	_, err = KeyIDOf("not a key")
	require.Error(t, err)
}
