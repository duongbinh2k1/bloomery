// Package webhooksig signs and verifies webhook bodies the way Bloomery
// does in both directions: outbound event deliveries (DESIGN §21) and
// inbound CI results (ADR 0057).
//
//	Bloomery-Signature: t=<unix>,v1=<hex(HMAC-SHA256(secret, t + "." + body))>
//
// A receiver checks that one v1 matches and that t is within Tolerance of
// its clock. Several v1 values may be sent while a secret is rotated.
package webhooksig

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Header carries the signature.
const Header = "Bloomery-Signature"

// Tolerance is how far a signature's timestamp may be from the receiver's clock.
const Tolerance = 5 * time.Minute

// ErrBadSignature is returned by Verify.
var ErrBadSignature = errors.New("webhook: bad signature")

// Sign returns the Header value for body at t.
func Sign(secret []byte, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + mac(secret, ts, body)
}

func mac(secret []byte, ts string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(ts))
	m.Write([]byte("."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// Verify checks a Header value against body: a v1 HMAC must match and t
// must be within Tolerance of now. It returns the signed time t; a
// receiver that remembers (t, body) can refuse a replay inside the window.
// Comparisons take constant time.
func Verify(secret []byte, header string, body []byte, now time.Time) (time.Time, error) {
	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return time.Time{}, fmt.Errorf("%w: malformed header", ErrBadSignature)
	}
	at := time.Unix(sec, 0)
	if d := now.Sub(at); d > Tolerance || d < -Tolerance {
		return time.Time{}, fmt.Errorf("%w: timestamp outside ±%s", ErrBadSignature, Tolerance)
	}
	want := mac(secret, ts, body)
	for _, s := range sigs {
		if hmac.Equal([]byte(s), []byte(want)) {
			return at, nil
		}
	}
	return time.Time{}, ErrBadSignature
}
