package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// What a secret already in the checkout does (policy scan.onBaseSecret,
// ADR 0054). Unset means warn.
const (
	baseSecretOff  = "off"
	baseSecretWarn = "warn"
	baseSecretFail = "fail"
)

// Outcomes of the base scan in the attestation (ADR 0054).
const (
	baseScanWarned = "warned"
)

// maxBaseScans bounds the base scans a runner remembers.
const maxBaseScans = 256

// baseScanCache remembers base scans by commit and allow list, so the
// stories of a foreach, which share a base commit, scan it once. It lives
// in memory: a runner upgrade may bring new rules, and a restart drops it.
type baseScanCache struct {
	mu   sync.Mutex
	scan map[string][]secretFinding
}

func (c *baseScanCache) get(key string) ([]secretFinding, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, ok := c.scan[key]
	return f, ok
}

func (c *baseScanCache) put(key string, found []secretFinding) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.scan == nil || len(c.scan) >= maxBaseScans {
		c.scan = map[string][]secretFinding{}
	}
	c.scan[key] = found
}

func baseScanKey(commit string, allow []string) string {
	h := sha256.Sum256([]byte(commit + "\x00" + strings.Join(allow, "\x00")))
	return hex.EncodeToString(h[:])
}

// scanBase scans the files an agent is about to read, before its sandbox
// starts (ADR 0054). A secret already in the repository would otherwise
// reach the agent and its model provider unchecked. Paths in the project's
// verify.secretAllow are skipped, as in the scan of the change.
func (x *execution) scanBase(ctx context.Context, ws *workspace) error {
	mode := baseSecretWarn
	if x.spec.Scan != nil && x.spec.Scan.OnBaseSecret != "" {
		mode = x.spec.Scan.OnBaseSecret
	}
	if x.spec.Kind != kindAgent || mode == baseSecretOff {
		return nil
	}
	allow := x.secretAllow()
	key := baseScanKey(ws.Base, allow)
	found, ok := x.r.baseScans.get(key)
	if !ok {
		paths, err := ws.tracked(ctx)
		if err != nil {
			return fail("workspace_failed", "base secret scan: %v", err)
		}
		found, _, err = scanPaths(ctx, x.r.scanner, ws.Dir, paths, allow)
		if err != nil {
			return err
		}
		x.r.baseScans.put(key, found)
	}
	res := &evidence.BaseSecretScan{Commit: ws.Base, Result: checkPassed, Findings: len(found)}
	x.baseScan = res
	if len(found) == 0 {
		x.system(ctx, "base secret scan of %s passed", ws.Base)
		return nil
	}
	if mode == baseSecretFail {
		res.Result = checkFailed
		return fail("base_secret_detected", "the repository at %s holds %d likely secret(s) the agent would read; the agent did not start. Remove and rotate them, or list fixture paths in the project's verify.secretAllow: %s",
			ws.Base, len(found), listFindings(found))
	}
	res.Result = baseScanWarned
	x.system(ctx, "warning: the repository at %s holds %d likely secret(s) the agent can read; remove and rotate them: %s",
		ws.Base, len(found), listFindings(found))
	return nil
}
