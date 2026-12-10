// Package authz implements scoped RBAC and job-role authorization (DESIGN §11.2).
package authz

import "context"

// Subject is who is acting.
type Subject struct {
	// ID is the user or service account id; "anonymous" in dev without auth.
	ID string
}

// Action names what the subject wants to do, e.g. "resource.apply".
type Action string

// Resource actions checked at admission.
const (
	ActionResourceApply  Action = "resource.apply"
	ActionResourceDelete Action = "resource.delete"
	ActionResourceRead   Action = "resource.read"
)

// Decision is the result of an authorization check.
type Decision struct {
	Allowed bool
	Reason  string
}

// Authorizer decides whether subject may perform action on target
// (a resource reference such as "Workflow project/core-gl/feature-delivery").
type Authorizer interface {
	Authorize(ctx context.Context, subject Subject, action Action, target string) (Decision, error)
}

// AllowAll allows everything. It is the dev default until RBAC lands (M5).
type AllowAll struct{}

// Authorize implements Authorizer.
func (AllowAll) Authorize(context.Context, Subject, Action, string) (Decision, error) {
	return Decision{Allowed: true, Reason: "allow-all authorizer (dev)"}, nil
}
