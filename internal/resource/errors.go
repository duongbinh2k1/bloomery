package resource

import (
	"errors"
	"fmt"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/policy"
)

// ErrNotFound is returned when a resource does not exist (or is deleted).
var ErrNotFound = errors.New("resource not found")

// Reason classifies an admission rejection. The API maps it to a Connect code.
type Reason string

// Rejection reasons.
const (
	// ReasonInvalid: the schema or a semantic rule failed.
	ReasonInvalid Reason = "INVALID"
	// ReasonPolicyViolation: a layer loosens a mandatory policy field set above it.
	ReasonPolicyViolation Reason = "POLICY_VIOLATION"
	// ReasonReferenceNotFound: the scope or a referenced resource does not exist.
	ReasonReferenceNotFound Reason = "REFERENCE_NOT_FOUND"
	// ReasonConflict: the change conflicts with existing resources.
	ReasonConflict Reason = "CONFLICT"
	// ReasonForbidden: the authorizer denied the action.
	ReasonForbidden Reason = "FORBIDDEN"
)

// AdmissionError rejects an apply or delete.
type AdmissionError struct {
	Ref        string
	Reason     Reason
	Problems   []Problem
	Violations []policy.Violation
}

func (e *AdmissionError) Error() string {
	parts := make([]string, 0, len(e.Problems)+len(e.Violations))
	for _, p := range e.Problems {
		parts = append(parts, p.String())
	}
	for _, v := range e.Violations {
		parts = append(parts, "policy violation: "+v.String())
	}
	return fmt.Sprintf("%s rejected (%s): %s", e.Ref, e.Reason, strings.Join(parts, "; "))
}

func reject(ref string, reason Reason, path, format string, args ...any) *AdmissionError {
	return &AdmissionError{Ref: ref, Reason: reason, Problems: []Problem{{Path: path, Message: fmt.Sprintf(format, args...)}}}
}

// Reject builds an AdmissionError with one problem, for other services that
// report errors the same way (e.g. the run service).
func Reject(ref string, reason Reason, path, format string, args ...any) *AdmissionError {
	return reject(ref, reason, path, format, args...)
}
