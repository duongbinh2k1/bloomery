// Package authn authenticates API callers (DESIGN §11.1). v0.1 has static
// users with bearer tokens, read from a users file; OIDC comes later.
package authn

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/authz"
)

// User is one static user.
type User struct {
	ID    string `yaml:"id"`
	Token string `yaml:"token"`
	// Roles may contain "org-admin" for bootstrap administrators.
	Roles []string `yaml:"roles,omitempty"`
}

// File is the users file format.
type File struct {
	Users []User `yaml:"users"`
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._@-]{0,62}$`)

// MinTokenLength rejects guessable tokens.
const MinTokenLength = 24

// Users authenticates bearer tokens.
type Users struct {
	byDigest map[[sha256.Size]byte]User
	ids      []string
}

// Parse validates a users file.
func Parse(data []byte) (*Users, error) {
	var f File
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse users file: %w", err)
	}
	u := &Users{byDigest: map[[sha256.Size]byte]User{}}
	for i, user := range f.Users {
		if !idPattern.MatchString(user.ID) || user.ID == authz.Anonymous.ID {
			return nil, fmt.Errorf("users[%d]: invalid id %q", i, user.ID)
		}
		if slices.Contains(u.ids, user.ID) {
			return nil, fmt.Errorf("users[%d]: duplicate id %q", i, user.ID)
		}
		if len(user.Token) < MinTokenLength {
			return nil, fmt.Errorf("users[%d] (%s): token must be at least %d characters", i, user.ID, MinTokenLength)
		}
		for _, r := range user.Roles {
			if r != authz.RoleOrgAdmin {
				return nil, fmt.Errorf("users[%d] (%s): unknown role %q (only %s is allowed here)", i, user.ID, r, authz.RoleOrgAdmin)
			}
		}
		d := sha256.Sum256([]byte(user.Token))
		if _, dup := u.byDigest[d]; dup {
			return nil, fmt.Errorf("users[%d] (%s): token reused", i, user.ID)
		}
		u.byDigest[d] = user
		u.ids = append(u.ids, user.ID)
	}
	if len(u.ids) == 0 {
		return nil, errors.New("users file has no users")
	}
	return u, nil
}

// Load reads a users file.
func Load(path string) (*Users, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read users file: %w", err)
	}
	return Parse(data)
}

// Authenticate maps a token to its user. Lookup is by sha256 digest, and the
// final comparison is constant time.
func (u *Users) Authenticate(token string) (User, bool) {
	d := sha256.Sum256([]byte(token))
	user, ok := u.byDigest[d]
	if !ok || subtle.ConstantTimeCompare([]byte(user.Token), []byte(token)) != 1 {
		return User{}, false
	}
	return user, true
}

// OrgAdmins returns the bootstrap org-admins.
func (u *Users) OrgAdmins() []string {
	var out []string
	for _, user := range u.byDigest {
		if slices.Contains(user.Roles, authz.RoleOrgAdmin) {
			out = append(out, user.ID)
		}
	}
	slices.Sort(out)
	return out
}

type ctxKey struct{}

// WithSubject returns ctx carrying sub.
func WithSubject(ctx context.Context, sub authz.Subject) context.Context {
	return context.WithValue(ctx, ctxKey{}, sub)
}

// SubjectFrom returns the authenticated subject, or Anonymous.
func SubjectFrom(ctx context.Context) authz.Subject {
	if sub, ok := ctx.Value(ctxKey{}).(authz.Subject); ok {
		return sub
	}
	return authz.Anonymous
}

// Middleware authenticates `Authorization: Bearer <token>`. With users nil
// (authentication disabled) every caller is Anonymous. Paths with a prefix
// in public (health checks) skip authentication.
func Middleware(users *Users, public []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if users == nil {
			next.ServeHTTP(w, r.WithContext(WithSubject(r.Context(), authz.Anonymous)))
			return
		}
		for _, p := range public {
			if strings.HasPrefix(r.URL.Path, p) {
				next.ServeHTTP(w, r)
				return
			}
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		user, valid := users.Authenticate(strings.TrimSpace(token))
		if !ok || !valid {
			w.Header().Set("WWW-Authenticate", `Bearer realm="bloomery"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"unauthenticated","message":"missing or invalid bearer token"}`))
			return
		}
		next.ServeHTTP(w, r.WithContext(WithSubject(r.Context(), authz.Subject{ID: user.ID})))
	})
}

// DevUserIDs are the users `bloomery dev` creates: one bootstrap admin and
// the people used by the examples.
var DevUserIDs = []string{"admin", "alice", "bob", "carol", "dave", "erin"}

// EnsureDevUsers creates path with random tokens for ids if it does not
// exist (mode 0600), and returns the parsed users. "admin" is org-admin.
func EnsureDevUsers(path string, ids []string) (*Users, bool, error) {
	if _, err := os.Stat(path); err == nil {
		u, err := Load(path)
		return u, false, err
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("stat users file: %w", err)
	}
	f := File{}
	for _, id := range ids {
		buf := make([]byte, 24)
		if _, err := rand.Read(buf); err != nil {
			return nil, false, fmt.Errorf("generate token: %w", err)
		}
		user := User{ID: id, Token: "bly_" + hex.EncodeToString(buf)}
		if id == "admin" {
			user.Roles = []string{authz.RoleOrgAdmin}
		}
		f.Users = append(f.Users, user)
	}
	data, err := yaml.Marshal(f)
	if err != nil {
		return nil, false, fmt.Errorf("encode users file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, fmt.Errorf("create users dir: %w", err)
	}
	header := []byte("# Dev users for `bloomery dev`. Local only: never commit this file.\n")
	if err := os.WriteFile(path, append(header, data...), 0o600); err != nil {
		return nil, false, fmt.Errorf("write users file: %w", err)
	}
	u, err := Parse(data)
	return u, true, err
}

// TokenFor returns the token of id in the users file at path (CLI dev helper).
func TokenFor(path, id string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read users file: %w", err)
	}
	var f File
	if err := yaml.Unmarshal(data, &f); err != nil {
		return "", fmt.Errorf("parse users file: %w", err)
	}
	for _, u := range f.Users {
		if u.ID == id {
			return u.Token, nil
		}
	}
	return "", fmt.Errorf("user %q not found in %s", id, path)
}
