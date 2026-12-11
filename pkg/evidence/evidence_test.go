package evidence

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The example from the DSSE protocol specification.
func TestPAEVector(t *testing.T) {
	require.Equal(t, "DSSEv1 29 http://example.com/HelloWorld 11 hello world",
		string(PAE("http://example.com/HelloWorld", []byte("hello world"))))
	require.Equal(t, "DSSEv1 0  0 ", string(PAE("", nil)))
}

type edSigner struct {
	key ed25519.PrivateKey
	id  string
}

func newSigner(t *testing.T) *edSigner {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := KeyID(k.Public())
	require.NoError(t, err)
	return &edSigner{key: k, id: id}
}

func (s *edSigner) KeyID() string { return s.id }
func (s *edSigner) Sign(_ context.Context, p []byte) ([]byte, error) {
	return ed25519.Sign(s.key, p), nil
}

func (s *edSigner) key4(t *testing.T, owner, isolation string) Key {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(s.key.Public())
	require.NoError(t, err)
	return Key{KeyID: s.id, PublicKey: der, Owner: owner, Isolation: isolation}
}

type ecSigner struct {
	key *ecdsa.PrivateKey
	id  string
}

func (s *ecSigner) KeyID() string { return s.id }
func (s *ecSigner) Sign(_ context.Context, p []byte) ([]byte, error) {
	sum := sha256.Sum256(p)
	return ecdsa.SignASN1(rand.Reader, s.key, sum[:])
}

func TestSignatureEd25519AndECDSA(t *testing.T) {
	ed := newSigner(t)
	ek, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	eid, err := KeyID(&ek.PublicKey)
	require.NoError(t, err)
	ec := &ecSigner{key: ek, id: eid}
	for _, s := range []Signer{ed, ec} {
		env, err := Sign(t.Context(), s, PayloadType, []byte(`{"a":1}`))
		require.NoError(t, err)
		keys := map[string]crypto.PublicKey{ed.id: ed.key.Public(), ec.id: &ek.PublicKey}
		kid, err := env.VerifySignature(keys)
		require.NoError(t, err)
		require.Equal(t, s.KeyID(), kid)
		env.Payload = []byte(`{"a":2}`)
		_, err = env.VerifySignature(keys)
		require.ErrorContains(t, err, "is invalid")
		_, err = env.VerifySignature(map[string]crypto.PublicKey{})
		require.ErrorIs(t, err, ErrNoSignature)
	}
	_, err = Envelope{}.VerifySignature(nil)
	require.ErrorContains(t, err, "no signatures")
}

// chain builds a run with two nodes; node "implement" has two tasks.
type chain struct {
	server, runner *edSigner
	bundle         Bundle
}

func buildChain(t *testing.T, isolation string) chain {
	t.Helper()
	ctx := t.Context()
	c := chain{server: newSigner(t), runner: newSigner(t)}
	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	add := func(kind, id string, s Signer, ptype string, subj []Subject, p any) Attestation {
		st, err := NewStatement(ptype, subj, p)
		require.NoError(t, err)
		env, err := SignStatement(ctx, s, st)
		require.NoError(t, err)
		a := Attestation{Kind: kind, ID: id, Envelope: env}
		c.bundle.Attestations = append(c.bundle.Attestations, a)
		return a
	}
	task := func(id, commit string) Attestation {
		return add(KindTask, id, c.runner, TaskPredicateType,
			[]Subject{{Name: SubjectCommit, Digest: map[string]string{"gitCommit": commit}}},
			TaskPredicate{RunID: "run-1", NodeKey: "implement", TaskID: id, RunnerID: "r1", Isolation: isolation,
				Succeeded: true, StartedAt: at, FinishedAt: at})
	}
	ref := func(prefix string, as ...Attestation) []Subject {
		var out []Subject
		for _, a := range as {
			out = append(out, Subject{Name: prefix + a.ID, Digest: map[string]string{"sha256": a.Envelope.Digest()}})
		}
		return out
	}
	t1, t2 := task("t1", "aaaa"), task("t2", "bbbb")
	n1 := add(KindNode, "implement#1", c.server, NodePredicateType, ref(SubjectTask, t1, t2),
		NodePredicate{RunID: "run-1", NodeKey: "implement", Visit: 1, Status: "succeeded", Approvals: []Approval{}})
	n2 := add(KindNode, "review#1", c.server, NodePredicateType, nil,
		NodePredicate{RunID: "run-1", NodeKey: "review", Visit: 1, Status: "succeeded",
			Approvals: []Approval{{User: "bob", Decision: "approve", At: at}}})
	add(KindRun, "run-1", c.server, RunPredicateType,
		append(ref(SubjectNode, n1, n2), Subject{Name: SubjectCommit, Digest: map[string]string{"gitCommit": "bbbb"}}),
		RunPredicate{RunID: "run-1", Workflow: "demo", Outcome: "succeeded"})
	c.bundle.Version, c.bundle.RunID = BundleVersion, "run-1"
	c.bundle.Keys = []Key{c.server.key4(t, OwnerServer, ""), c.runner.key4(t, "runner:r1", isolation)}
	return c
}

func TestVerifyValidChain(t *testing.T) {
	c := buildChain(t, "container")
	var commits []string
	rep := Verify(c.bundle, Options{CheckCommit: func(sha string) error { commits = append(commits, sha); return nil }})
	require.True(t, rep.Valid, "%+v", rep)
	require.Len(t, rep.Entries, 5)
	for _, e := range rep.Entries {
		require.False(t, e.LowAssurance)
	}
	require.Equal(t, "runner:r1", rep.Entries[0].Signer)
	require.Equal(t, "server", rep.Entries[4].Signer)
	require.ElementsMatch(t, []string{"aaaa", "bbbb", "bbbb"}, commits)

	raw, err := json.Marshal(c.bundle)
	require.NoError(t, err)
	require.True(t, VerifyJSON(raw, Options{}).Valid)
}

func TestProcessIsolationIsLowAssurance(t *testing.T) {
	rep := Verify(buildChain(t, "process").bundle, Options{})
	require.True(t, rep.Valid)
	require.True(t, rep.Entries[0].LowAssurance)
	require.False(t, rep.Entries[2].LowAssurance, "only task attestations carry isolation")
}

// onlyInvalid asserts exactly one entry failed and returns it.
func onlyInvalid(t *testing.T, rep Report) EntryReport {
	t.Helper()
	require.False(t, rep.Valid)
	bad := rep.Invalid()
	require.Len(t, bad, 1, "%+v", bad)
	return bad[0]
}

// One changed byte anywhere in an envelope's payload, in the bundle's JSON
// text, is reported on that envelope only.
func TestOneByteChangePointsAtTheEnvelope(t *testing.T) {
	c := buildChain(t, "container")
	raw, err := json.Marshal(c.bundle)
	require.NoError(t, err)
	for i, a := range c.bundle.Attestations {
		b64 := base64.StdEncoding.EncodeToString(a.Envelope.Payload)
		at := strings.Index(string(raw), b64)
		require.Positive(t, at)
		for _, off := range []int{0, len(b64) / 2, len(b64) - 8} {
			mut := append([]byte{}, raw...)
			if mut[at+off] == 'A' {
				mut[at+off] = 'B'
			} else {
				mut[at+off] = 'A'
			}
			bad := onlyInvalid(t, VerifyJSON(mut, Options{}))
			require.Equal(t, i, bad.Index, "payload of entry %d, offset %d", i, off)
		}
		// The signature too.
		sig := base64.StdEncoding.EncodeToString(a.Envelope.Signatures[0].Sig)
		at = strings.Index(string(raw), sig)
		mut := append([]byte{}, raw...)
		mut[at+3] ^= 1
		bad := onlyInvalid(t, VerifyJSON(mut, Options{}))
		require.Equal(t, i, bad.Index)
	}
}

func TestBrokenEntryJSONIsReportedOnTheEntry(t *testing.T) {
	c := buildChain(t, "container")
	raw, err := json.Marshal(c.bundle)
	require.NoError(t, err)
	at := strings.Index(string(raw), `"payloadType"`)
	mut := append([]byte{}, raw...)
	mut[at] = '{'
	bad := onlyInvalid(t, VerifyJSON(mut, Options{}))
	require.Equal(t, 0, bad.Index)
	require.Contains(t, bad.Errors[0], "not valid JSON")

	// A syntax error in the third entry.
	third := strings.Index(string(raw), `"kind":"node","id":"review#1"`)
	require.Positive(t, third)
	mut = append([]byte{}, raw...)
	mut[third+1] = '#'
	bad = onlyInvalid(t, VerifyJSON(mut, Options{}))
	require.Equal(t, 3, bad.Index, "a renamed key is still reported on its entry")
	mut[third+1], mut[third] = 'k', '#'
	bad = onlyInvalid(t, VerifyJSON(mut, Options{}))
	require.Equal(t, 3, bad.Index, "a syntax error too")

	// Valid JSON of the wrong shape.
	var rb rawBundle
	require.NoError(t, json.Unmarshal(raw, &rb))
	rb.Attestations[1] = json.RawMessage(`42`)
	mut, err = json.Marshal(rb)
	require.NoError(t, err)
	bad = onlyInvalid(t, VerifyJSON(mut, Options{}))
	require.Equal(t, 1, bad.Index)
	require.Contains(t, bad.Errors[0], "cannot decode")

	// Outside the attestations: bundle-level only.
	keys := strings.Index(string(raw), `"keys"`)
	mut = append([]byte{}, raw...)
	mut[keys] = '#'
	rep := VerifyJSON(mut, Options{})
	require.False(t, rep.Valid)
	require.Empty(t, rep.Entries)

	rep = VerifyJSON([]byte("{"), Options{})
	require.False(t, rep.Valid)
	require.Contains(t, rep.Errors[0], "bundle:")
}

func TestReSignedChangeBreaksTheChainAtTheChild(t *testing.T) {
	c := buildChain(t, "container")
	// A runner key holder rewrites its own task after the fact.
	a := c.bundle.Attestations[1]
	st, err := ParseStatement(a.Envelope)
	require.NoError(t, err)
	st.Subject[0].Digest["gitCommit"] = "cccc"
	a.Envelope, err = SignStatement(t.Context(), c.runner, st)
	require.NoError(t, err)
	c.bundle.Attestations[1] = a
	bad := onlyInvalid(t, Verify(c.bundle, Options{}))
	require.Equal(t, 1, bad.Index)
	require.Contains(t, bad.Errors[0], "does not match node's subject")
}

func TestRolesAndCompleteness(t *testing.T) {
	t.Run("task signed by the server", func(t *testing.T) {
		c := buildChain(t, "container")
		c.bundle.Keys[1].Owner = "runner:other"
		bad := Verify(c.bundle, Options{}).Invalid()
		require.Len(t, bad, 2)
		require.Contains(t, bad[0].Errors[0], `predicate names runner "r1"`)
	})
	t.Run("node signed by a runner", func(t *testing.T) {
		c := buildChain(t, "container")
		c.bundle.Keys[0].Owner = "runner:r9"
		rep := Verify(c.bundle, Options{})
		require.Len(t, rep.Invalid(), 3)
	})
	t.Run("missing task", func(t *testing.T) {
		c := buildChain(t, "container")
		c.bundle.Attestations = c.bundle.Attestations[1:]
		bad := onlyInvalid(t, Verify(c.bundle, Options{}))
		require.Equal(t, "node", bad.Kind)
		require.Contains(t, bad.Errors[0], "attestation:task/t1 is not in the bundle")
	})
	t.Run("extra task", func(t *testing.T) {
		c := buildChain(t, "container")
		extra := c.bundle.Attestations[0]
		st, _ := ParseStatement(extra.Envelope)
		var p TaskPredicate
		require.NoError(t, json.Unmarshal(st.Predicate, &p))
		p.TaskID = "t9"
		st2, err := NewStatement(TaskPredicateType, st.Subject, p)
		require.NoError(t, err)
		extra.ID = "t9"
		extra.Envelope, err = SignStatement(t.Context(), c.runner, st2)
		require.NoError(t, err)
		c.bundle.Attestations = append(c.bundle.Attestations, extra)
		bad := onlyInvalid(t, Verify(c.bundle, Options{}))
		require.Equal(t, "t9", bad.ID)
		require.Contains(t, bad.Errors[0], "not referenced")
	})
	t.Run("locator lies", func(t *testing.T) {
		c := buildChain(t, "container")
		c.bundle.Attestations[0].ID = "t2"
		rep := Verify(c.bundle, Options{})
		require.False(t, rep.Valid)
		require.Contains(t, rep.Entries[0].Errors[0], "does not match the locator")
	})
	t.Run("no run", func(t *testing.T) {
		c := buildChain(t, "container")
		c.bundle.Attestations = c.bundle.Attestations[:4]
		rep := Verify(c.bundle, Options{})
		require.False(t, rep.Valid)
		require.Contains(t, rep.Errors, "bundle: 0 run attestations, want 1")
	})
	t.Run("untrusted keys", func(t *testing.T) {
		c := buildChain(t, "container")
		other := newSigner(t)
		rep := Verify(c.bundle, Options{Trust: []Key{other.key4(t, OwnerServer, "")}})
		require.Len(t, rep.Invalid(), 5)
		require.Contains(t, rep.Entries[0].Errors[0], ErrNoSignature.Error())
	})
	t.Run("forged key id", func(t *testing.T) {
		c := buildChain(t, "container")
		c.bundle.Keys[0].KeyID = c.runner.id
		rep := Verify(c.bundle, Options{})
		require.False(t, rep.Valid)
		require.Contains(t, rep.Errors[0], "key id does not match")
	})
	t.Run("commit check", func(t *testing.T) {
		c := buildChain(t, "container")
		rep := Verify(c.bundle, Options{CheckCommit: func(sha string) error {
			if sha == "aaaa" {
				return errors.New("not in repository")
			}
			return nil
		}})
		bad := onlyInvalid(t, rep)
		require.Equal(t, "t1", bad.ID)
		require.Equal(t, "commit aaaa: not in repository", bad.Errors[0])
	})
	t.Run("wrong version and run", func(t *testing.T) {
		c := buildChain(t, "container")
		c.bundle.Version, c.bundle.RunID = "x", "run-2"
		rep := Verify(c.bundle, Options{})
		require.False(t, rep.Valid)
		require.Len(t, rep.Invalid(), 5)
		require.Contains(t, rep.Errors[0], "version")
	})
}

func TestParseStatementRejects(t *testing.T) {
	_, err := ParseStatement(Envelope{PayloadType: "text/plain"})
	require.ErrorContains(t, err, "payload type")
	_, err = ParseStatement(Envelope{PayloadType: PayloadType, Payload: []byte("{")})
	require.ErrorContains(t, err, "decode")
	_, err = ParseStatement(Envelope{PayloadType: PayloadType, Payload: []byte(`{"_type":"x"}`)})
	require.ErrorContains(t, err, "statement type")
	st, err := NewStatement(RunPredicateType, nil, struct{}{})
	require.NoError(t, err)
	require.NotNil(t, st.Subject)
}

func TestNodeIDOf(t *testing.T) {
	i := 2
	require.Equal(t, "build#1", NodeIDOf("build", 1, nil))
	require.Equal(t, "build#1[2]", NodeIDOf("build", 1, &i))
}
