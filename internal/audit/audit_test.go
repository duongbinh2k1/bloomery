package audit

import (
	"encoding/hex"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestComputeHashIsCanonical(t *testing.T) {
	org := pgtype.UUID{Bytes: [16]byte{0x12, 0x34}, Valid: true}
	ts := time.Date(2026, 12, 10, 1, 2, 3, 456789000, time.FixedZone("ICT", 7*3600))

	a, err := computeHash(nil, org, ts, "alice", "resource.apply", "Unit org/a", []byte(`{"b":1,"a":[1,2]}`))
	require.NoError(t, err)
	// Same data, different key order and whitespace, same instant in UTC.
	b, err := computeHash(nil, org, ts.UTC(), "alice", "resource.apply", "Unit org/a", []byte("{ \"a\": [1, 2], \"b\": 1.0 }"))
	require.NoError(t, err)
	require.Equal(t, hex.EncodeToString(a), hex.EncodeToString(b))

	c, err := computeHash(a, org, ts, "alice", "resource.apply", "Unit org/a", []byte(`{"b":1,"a":[1,2]}`))
	require.NoError(t, err)
	require.NotEqual(t, a, c, "prev_hash is part of the hash")
}

func TestUUIDString(t *testing.T) {
	u := pgtype.UUID{Bytes: [16]byte{0xde, 0xad, 0xbe, 0xef, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}, Valid: true}
	require.Equal(t, "deadbeef-0102-0304-0506-0708090a0b0c", UUIDString(u))
}
