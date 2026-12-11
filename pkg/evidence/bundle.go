package evidence

import (
	"bytes"
	"crypto"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// BundleVersion identifies the bundle format.
const BundleVersion = "bloomery.dev/evidence/v0.1"

// Attestation kinds.
const (
	KindTask = "task"
	KindNode = "node"
	KindRun  = "run"
)

// OwnerServer is the owner of server keys; runner keys are "runner:<id>".
const OwnerServer = "server"

// Bundle is everything needed to verify a run offline: its attestations and
// the public keys valid when they were signed (DESIGN §19.4).
type Bundle struct {
	Version      string        `json:"version"`
	RunID        string        `json:"runId"`
	Attestations []Attestation `json:"attestations"`
	Keys         []Key         `json:"keys"`
}

// Attestation is one envelope with an unsigned locator: Kind and ID only say
// where it belongs in the chain; verification trusts the signed payload.
type Attestation struct {
	Kind     string   `json:"kind"`
	ID       string   `json:"id"` // task id, NodeIDOf(key, visit, item), or run id
	Envelope Envelope `json:"envelope"`
}

// Key is a trusted public key.
type Key struct {
	KeyID     string `json:"keyid"`
	PublicKey []byte `json:"publicKey"` // PKIX DER
	Owner     string `json:"owner"`     // "server" or "runner:<id>"
	Isolation string `json:"isolation,omitempty"`
}

// rawBundle decodes attestations one by one so a damaged entry is reported
// as that entry, not as an unreadable bundle.
type rawBundle struct {
	Version      string            `json:"version"`
	RunID        string            `json:"runId"`
	Attestations []json.RawMessage `json:"attestations"`
	Keys         []Key             `json:"keys"`
}

// Options tune Verify.
type Options struct {
	// Trust replaces the bundle's own keys when set.
	Trust []Key
	// CheckCommit, when set, is called for every commit a statement names
	// (for example to look it up in a local repository).
	CheckCommit func(sha string) error
}

// Report is the result of verifying a bundle.
type Report struct {
	Valid   bool          `json:"valid"`
	RunID   string        `json:"runId"`
	Errors  []string      `json:"errors,omitempty"` // bundle-level
	Entries []EntryReport `json:"entries"`
}

// EntryReport is the result for one attestation.
type EntryReport struct {
	Index        int      `json:"index"`
	Kind         string   `json:"kind"`
	ID           string   `json:"id"`
	KeyID        string   `json:"keyid,omitempty"`
	Signer       string   `json:"signer,omitempty"`
	Valid        bool     `json:"valid"`
	LowAssurance bool     `json:"lowAssurance,omitempty"`
	Errors       []string `json:"errors,omitempty"`
}

// Where names the entry in messages: "attestations[3] (task 1f2e…)".
func (e EntryReport) Where() string {
	return fmt.Sprintf("attestations[%d] (%s %s)", e.Index, e.Kind, e.ID)
}

// Invalid lists the entries that failed.
func (r Report) Invalid() []EntryReport {
	var out []EntryReport
	for _, e := range r.Entries {
		if !e.Valid {
			out = append(out, e)
		}
	}
	return out
}

type entry struct {
	rep    *EntryReport
	env    Envelope
	st     Statement
	sigOK  bool // signature verified and statement parsed
	digest string
	refs   int
}

// VerifyJSON parses raw as a bundle and verifies it.
func VerifyJSON(raw []byte, opts Options) Report {
	var rb rawBundle
	if err := json.Unmarshal(raw, &rb); err != nil {
		rep := Report{Errors: []string{"bundle: " + err.Error()}}
		if i, ok := locate(raw); ok {
			rep.Entries = []EntryReport{{Index: i, Errors: []string{"not valid JSON: " + err.Error()}}}
		}
		return rep
	}
	return verify(rb, opts)
}

// locate finds the attestation a JSON syntax error is in by streaming the
// bundle's tokens up to the error.
func locate(raw []byte) (int, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	depth, index := 0, -1
	inAtt, wantKey, lastKey := false, false, ""
	for {
		tok, err := dec.Token()
		if err != nil {
			return index, inAtt && index >= 0
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				if inAtt && depth == 2 {
					index++
				}
				if depth == 1 && v == '[' && lastKey == "attestations" {
					inAtt = true
				}
				depth++
				wantKey = v == '{'
			case '}', ']':
				depth--
				if depth == 1 {
					inAtt = false
				}
				wantKey = depth > 0
			}
			continue
		case string:
			if wantKey && depth == 1 {
				lastKey = v
			}
		default:
			if inAtt && depth == 2 {
				index++
			}
		}
		if depth == 1 {
			wantKey = !wantKey
		}
	}
}

// Verify checks signatures, signer roles, the run → node → task digest
// chain and, optionally, commits.
func Verify(b Bundle, opts Options) Report {
	rb := rawBundle{Version: b.Version, RunID: b.RunID, Keys: b.Keys}
	for _, a := range b.Attestations {
		raw, err := json.Marshal(a)
		if err != nil {
			return Report{Errors: []string{"bundle: " + err.Error()}}
		}
		rb.Attestations = append(rb.Attestations, raw)
	}
	return verify(rb, opts)
}

func verify(rb rawBundle, opts Options) Report {
	rep := Report{RunID: rb.RunID, Entries: make([]EntryReport, len(rb.Attestations))}
	if rb.Version != BundleVersion {
		rep.Errors = append(rep.Errors, fmt.Sprintf("bundle: version %q, want %q", rb.Version, BundleVersion))
	}
	keys, owners, errs := trustedKeys(rb.Keys, opts.Trust)
	rep.Errors = append(rep.Errors, errs...)

	entries := make([]*entry, len(rb.Attestations))
	for i, raw := range rb.Attestations {
		e := &entry{rep: &rep.Entries[i]}
		e.rep.Index = i
		entries[i] = e
		var loc struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(raw, &loc) == nil {
			e.rep.Kind, e.rep.ID = loc.Kind, loc.ID
		}
		var a Attestation
		if err := json.Unmarshal(raw, &a); err != nil {
			e.fail("cannot decode: %v", err)
			continue
		}
		e.rep.Kind, e.rep.ID, e.env = a.Kind, a.ID, a.Envelope
		e.digest = a.Envelope.Digest()
		checkEntry(e, keys, owners, rb.RunID, opts)
	}
	checkChain(&rep, entries)
	rep.Valid = len(rep.Errors) == 0
	for _, e := range entries {
		if len(e.rep.Errors) == 0 {
			e.rep.Valid = true
		} else {
			rep.Valid = false
		}
	}
	return rep
}

func (e *entry) fail(format string, args ...any) {
	e.rep.Errors = append(e.rep.Errors, fmt.Sprintf(format, args...))
}

func trustedKeys(bundle, trust []Key) (map[string]crypto.PublicKey, map[string]Key, []string) {
	src := bundle
	if trust != nil {
		src = trust
	}
	keys := map[string]crypto.PublicKey{}
	owners := map[string]Key{}
	var errs []string
	for _, k := range src {
		pub, err := x509.ParsePKIXPublicKey(k.PublicKey)
		if err != nil {
			errs = append(errs, fmt.Sprintf("key %s: %v", k.KeyID, err))
			continue
		}
		id, err := KeyID(pub)
		if err != nil || id != k.KeyID {
			errs = append(errs, fmt.Sprintf("key %s: key id does not match the public key", k.KeyID))
			continue
		}
		keys[id], owners[id] = pub, k
	}
	return keys, owners, errs
}

var predicateOf = map[string]string{KindTask: TaskPredicateType, KindNode: NodePredicateType, KindRun: RunPredicateType}

func checkEntry(e *entry, keys map[string]crypto.PublicKey, owners map[string]Key, runID string, opts Options) {
	want, ok := predicateOf[e.rep.Kind]
	if !ok {
		e.fail("unknown kind %q", e.rep.Kind)
		return
	}
	kid, err := e.env.VerifySignature(keys)
	if err != nil {
		e.fail("signature: %v", err)
		return
	}
	e.rep.KeyID, e.rep.Signer = kid, owners[kid].Owner
	st, err := ParseStatement(e.env)
	if err != nil {
		e.fail("%v", err)
		return
	}
	e.st = st
	if st.PredicateType != want {
		e.fail("predicate type %q, want %q", st.PredicateType, want)
		return
	}
	e.sigOK = true
	var head struct {
		RunID     string `json:"runId"`
		TaskID    string `json:"taskId"`
		NodeKey   string `json:"nodeKey"`
		Visit     int    `json:"visit"`
		ItemIndex *int   `json:"itemIndex"`
		RunnerID  string `json:"runnerId"`
		Isolation string `json:"isolation"`
	}
	if err := json.Unmarshal(st.Predicate, &head); err != nil {
		e.fail("predicate: %v", err)
		return
	}
	if head.RunID != runID {
		e.fail("predicate runId %q is not the bundle's run %q", head.RunID, runID)
	}
	id := map[string]string{KindTask: head.TaskID, KindNode: NodeIDOf(head.NodeKey, head.Visit, head.ItemIndex), KindRun: head.RunID}[e.rep.Kind]
	if id != e.rep.ID {
		e.fail("signed %s id %q does not match the locator %q", e.rep.Kind, id, e.rep.ID)
	}
	switch e.rep.Kind {
	case KindTask:
		if e.rep.Signer != "runner:"+head.RunnerID {
			e.fail("signed by %q, but the predicate names runner %q", e.rep.Signer, head.RunnerID)
		}
		e.rep.LowAssurance = head.Isolation == "process" || head.Isolation == ""
	default:
		if e.rep.Signer != OwnerServer {
			e.fail("signed by %q, want the server", e.rep.Signer)
		}
	}
	if opts.CheckCommit != nil {
		for _, s := range st.Subject {
			if sha := s.Digest["gitCommit"]; sha != "" {
				if err := opts.CheckCommit(sha); err != nil {
					e.fail("commit %s: %v", sha, err)
				}
			}
		}
	}
}

// checkChain matches every attestation subject of the run and nodes to an
// entry of the bundle. A link is reported on the side that is wrong: a
// subject whose target is missing on the parent, a digest mismatch on the
// child when the parent's signature holds (and only if the child's own
// signature does not already explain it), an unreferenced entry on itself.
func checkChain(rep *Report, entries []*entry) {
	byName := map[string]*entry{}
	var runs []*entry
	// A missing subject is the parent's fault only if every entry could be
	// placed; otherwise the damaged entry is likely the missing one.
	allPlaced := true
	for _, e := range entries {
		switch e.rep.Kind {
		case KindTask:
			byName[SubjectTask+e.rep.ID] = e
		case KindNode:
			byName[SubjectNode+e.rep.ID] = e
		case KindRun:
			runs = append(runs, e)
		default:
			allPlaced = false
		}
	}
	if len(runs) != 1 {
		rep.Errors = append(rep.Errors, fmt.Sprintf("bundle: %d run attestations, want 1", len(runs)))
	}
	walk := func(parent *entry, prefix string) {
		if !parent.sigOK {
			return
		}
		for _, s := range parent.st.Subject {
			if !strings.HasPrefix(s.Name, prefix) {
				continue
			}
			child, ok := byName[s.Name]
			if !ok {
				if allPlaced {
					parent.fail("subject %s is not in the bundle", s.Name)
				}
				continue
			}
			child.refs++
			if child.digest != s.Digest["sha256"] && child.sigOK {
				child.fail("digest %s does not match %s's subject %s", child.digest, parent.rep.Kind, s.Digest["sha256"])
			}
		}
	}
	for _, r := range runs {
		walk(r, SubjectNode)
	}
	for _, e := range entries {
		if e.rep.Kind == KindNode {
			walk(e, SubjectTask)
		}
	}
	// An entry whose parents cannot all be read may be referenced by one of
	// them; only report unreferenced entries when every parent verified.
	readable := map[string]bool{KindTask: allPlaced, KindNode: allPlaced}
	for _, e := range entries {
		switch {
		case e.rep.Kind == KindNode && !e.sigOK:
			readable[KindTask] = false
		case e.rep.Kind == KindRun && !e.sigOK:
			readable[KindNode] = false
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if e := byName[n]; e.refs == 0 && e.sigOK && readable[e.rep.Kind] {
			e.fail("not referenced by any %s attestation", map[string]string{KindTask: "node", KindNode: "run"}[e.rep.Kind])
		}
	}
}
