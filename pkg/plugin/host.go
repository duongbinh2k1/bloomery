package plugin

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// ErrSecretNotSet is a secret name with no value (ADR 0038).
var ErrSecretNotSet = errors.New("secret is not set")

// Secrets resolves secret names, the values of `*Env` settings, to their
// current values (ADR 0038). Implementations cache; callers ask each time
// they use a secret and keep no copy, so rotations take effect.
type Secrets interface {
	Secret(ctx context.Context, name string) (string, error)
}

// EnvSecrets reads secrets from the process environment.
type EnvSecrets struct{}

// Secret implements Secrets.
func (EnvSecrets) Secret(_ context.Context, name string) (string, error) {
	if v := os.Getenv(name); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("environment variable %s: %w", name, ErrSecretNotSet)
}

// Host is what the process building a plugin gives it. The zero Host
// reads secrets from the environment.
type Host struct {
	Secrets Secrets
}

// Secret returns the current value of the secret called name.
func (h Host) Secret(ctx context.Context, name string) (string, error) {
	if h.Secrets == nil {
		return EnvSecrets{}.Secret(ctx, name)
	}
	return h.Secrets.Secret(ctx, name)
}

// SecretVar is a secret a plugin reads where it uses it.
type SecretVar struct {
	host Host
	name string
}

// Var returns the secret called name. It does not read it.
func (h Host) Var(name string) SecretVar { return SecretVar{host: h, name: name} }

// Name is the secret's name.
func (v SecretVar) Name() string { return v.name }

// Get returns the secret's current value.
func (v SecretVar) Get(ctx context.Context) (string, error) { return v.host.Secret(ctx, v.name) }

// Check reads the secret once, so a missing one fails when the plugin is
// built rather than on first use.
func (v SecretVar) Check(ctx context.Context) error {
	_, err := v.Get(ctx)
	return err
}
