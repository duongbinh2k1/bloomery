package authn

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/authz"
)

// SessionCookie holds a browser session id.
const SessionCookie = "bloomery_session"

// Sign-in methods a request was authenticated by.
const (
	MethodStatic   = "static"   // users-file token
	MethodAPIToken = "apiToken" // personal API token
	MethodSession  = "session"  // browser session cookie
	MethodNone     = "none"     // authentication disabled
)

// Auth authenticates requests. Users and Credentials may each be nil; an
// Auth with neither accepts nobody. A nil *Auth disables authentication.
type Auth struct {
	Users       *Users
	Credentials *Credentials
}

type methodKey struct{}

// MethodFrom reports how the request in ctx was authenticated.
func MethodFrom(ctx context.Context) string {
	if m, ok := ctx.Value(methodKey{}).(string); ok {
		return m
	}
	return MethodNone
}

func withUser(r *http.Request, id, method string) *http.Request {
	ctx := WithSubject(r.Context(), authz.Subject{ID: id})
	return r.WithContext(context.WithValue(ctx, methodKey{}, method))
}

// Authenticate maps a request to a user: `Authorization: Bearer` with a
// users-file or personal API token, otherwise a session cookie on a request
// that cannot come from another site (see sameOrigin).
func (a *Auth) Authenticate(r *http.Request) (string, string, bool) {
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		tok = strings.TrimSpace(tok)
		if !ok || tok == "" {
			return "", "", false
		}
		if strings.HasPrefix(tok, APITokenPrefix) {
			if a.Credentials == nil {
				return "", "", false
			}
			id, ok := a.Credentials.token(r.Context(), tok)
			return id, MethodAPIToken, ok
		}
		if a.Users == nil {
			return "", "", false
		}
		u, ok := a.Users.Authenticate(tok)
		return u.ID, MethodStatic, ok
	}
	c, err := r.Cookie(SessionCookie)
	if err != nil || a.Credentials == nil || !sameOrigin(r) {
		return "", "", false
	}
	id, ok := a.Credentials.session(r.Context(), c.Value)
	return id, MethodSession, ok
}

// apiContentTypes are the Connect, gRPC-Web and JSON content types. A
// cross-site page cannot send them without a CORS preflight, which this
// server never grants, so a cookie on such a request is not a forged one.
var apiContentTypes = []string{"application/json", "application/proto", "application/connect+", "application/grpc-web"}

// sameOrigin is the CSRF check for cookie-authenticated requests: a POST
// with an API content type, and a matching Origin when the browser sends
// one.
func sameOrigin(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	ct := r.Header.Get("Content-Type")
	ok := false
	for _, p := range apiContentTypes {
		if strings.HasPrefix(ct, p) {
			ok = true
		}
	}
	if !ok {
		return false
	}
	return originMatches(r)
}

// originMatches is true when Origin is absent or names this host.
func originMatches(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

// Middleware authenticates every request except paths with a prefix in
// public. With a nil auth (authentication disabled) every caller is
// Anonymous.
func Middleware(a *Auth, public []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a == nil {
			next.ServeHTTP(w, withUser(r, authz.Anonymous.ID, MethodNone))
			return
		}
		for _, p := range public {
			if strings.HasPrefix(r.URL.Path, p) {
				next.ServeHTTP(w, r)
				return
			}
		}
		id, method, ok := a.Authenticate(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="bloomery"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"unauthenticated","message":"missing or invalid credentials"}`))
			return
		}
		next.ServeHTTP(w, withUser(r, id, method))
	})
}
