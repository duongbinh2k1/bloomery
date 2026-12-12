package scim

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

const (
	// Prefix is where SCIM is served; it is public and authenticates with
	// its own bearer token.
	Prefix      = "/scim/v2/"
	contentType = "application/scim+json"
	maxBody     = 1 << 20
	// maxStartIndex keeps the offset within int32.
	maxStartIndex = 1 << 30

	listSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	errorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"
	patchSchema = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	spcSchema   = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
)

// Handler serves SCIM under Prefix.
type Handler struct {
	svc   *Service
	token plugin.SecretVar
	log   *slog.Logger
	mux   *http.ServeMux
}

// NewHandler serves svc to requests bearing the secret cfg names. It
// fails when the secret is not set, so a typo is found at start.
func NewHandler(ctx context.Context, svc *Service, cfg Config, secrets plugin.Secrets, log *slog.Logger) (*Handler, error) {
	env := cfg.TokenEnv
	if env == "" {
		env = DefaultTokenEnv
	}
	h := &Handler{svc: svc, token: plugin.Host{Secrets: secrets}.Var(env), log: log, mux: http.NewServeMux()}
	if tok, err := h.token.Get(ctx); err != nil || tok == "" {
		return nil, fmt.Errorf("auth.scim: secret %s is not set", env)
	}
	h.mux.HandleFunc("GET "+Prefix+"ServiceProviderConfig", h.serviceProviderConfig)
	h.mux.HandleFunc("GET "+Prefix+"Users", h.listUsers)
	h.mux.HandleFunc("POST "+Prefix+"Users", h.createUser)
	h.mux.HandleFunc("GET "+Prefix+"Users/{id}", h.getUser)
	h.mux.HandleFunc("PUT "+Prefix+"Users/{id}", h.replaceUser)
	h.mux.HandleFunc("PATCH "+Prefix+"Users/{id}", h.patchUser)
	h.mux.HandleFunc("DELETE "+Prefix+"Users/{id}", h.deleteUser)
	h.mux.HandleFunc("GET "+Prefix+"Groups", h.listGroups)
	h.mux.HandleFunc("POST "+Prefix+"Groups", h.createGroup)
	h.mux.HandleFunc("GET "+Prefix+"Groups/{id}", h.getGroup)
	h.mux.HandleFunc("PUT "+Prefix+"Groups/{id}", h.replaceGroup)
	h.mux.HandleFunc("PATCH "+Prefix+"Groups/{id}", h.patchGroup)
	h.mux.HandleFunc("DELETE "+Prefix+"Groups/{id}", h.deleteGroup)
	h.mux.HandleFunc(Prefix, func(w http.ResponseWriter, r *http.Request) {
		h.fail(w, r, errorf(404, "", "%s %s is not supported", r.Method, r.URL.Path))
	})
	return h, nil
}

// ServeHTTP authenticates the identity provider and serves the request.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
		h.write(w, http.StatusUnauthorized, errorBody(errorf(401, "", "a valid SCIM bearer token is required")))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	h.mux.ServeHTTP(w, r)
}

// authorized compares the bearer token in constant time. The secret is
// read per request so a rotated token takes effect without a restart.
func (h *Handler) authorized(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || got == "" {
		return false
	}
	want, err := h.token.Get(r.Context())
	if err != nil || want == "" {
		h.log.ErrorContext(r.Context(), "scim token unavailable", "secret", h.token.Name(), "error", err)
		return false
	}
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func (h *Handler) serviceProviderConfig(w http.ResponseWriter, _ *http.Request) {
	no := map[string]bool{"supported": false}
	h.write(w, http.StatusOK, map[string]any{
		"schemas":        []string{spcSchema},
		"patch":          map[string]bool{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": MaxPageSize},
		"changePassword": no,
		"sort":           no,
		"etag":           no,
		"authenticationSchemes": []map[string]any{{"type": "oauthbearertoken", "name": "Bearer token",
			"description": "The token in auth.scim.tokenEnv", "primary": true}},
	})
}

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	f, start, count, err := listParams(r, userSchema, "username", "externalid")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	users, total, err := h.svc.ListUsers(r.Context(), f, start, count)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res := make([]any, len(users))
	for i, u := range users {
		res[i] = userBody(u)
	}
	h.write(w, http.StatusOK, listBody(res, total, start))
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	in, err := ParseUser(raw)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, err := h.svc.CreateUser(r.Context(), in)
	h.respond(w, r, http.StatusCreated, err, func() any { return userBody(u) })
}

func (h *Handler) getUser(w http.ResponseWriter, r *http.Request) {
	u, err := h.svc.GetUser(r.Context(), r.PathValue("id"))
	h.respond(w, r, http.StatusOK, err, func() any { return userBody(u) })
}

func (h *Handler) replaceUser(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	in, err := ParseUser(raw)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, err := h.svc.ReplaceUser(r.Context(), r.PathValue("id"), in)
	h.respond(w, r, http.StatusOK, err, func() any { return userBody(u) })
}

func (h *Handler) patchUser(w http.ResponseWriter, r *http.Request) {
	ops, err := readPatch(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, err := h.svc.PatchUser(r.Context(), r.PathValue("id"), ops)
	h.respond(w, r, http.StatusOK, err, func() any { return userBody(u) })
}

func (h *Handler) deleteUser(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, http.StatusNoContent, h.svc.DeleteUser(r.Context(), r.PathValue("id")), nil)
}

func (h *Handler) listGroups(w http.ResponseWriter, r *http.Request) {
	f, start, count, err := listParams(r, groupSchema, "displayname", "externalid")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	groups, total, err := h.svc.ListGroups(r.Context(), f, start, count, withMembers(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res := make([]any, len(groups))
	for i, g := range groups {
		res[i] = groupBody(g, withMembers(r))
	}
	h.write(w, http.StatusOK, listBody(res, total, start))
}

func (h *Handler) createGroup(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	in, err := ParseGroup(raw)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	g, err := h.svc.CreateGroup(r.Context(), in)
	h.respond(w, r, http.StatusCreated, err, func() any { return groupBody(g, true) })
}

func (h *Handler) getGroup(w http.ResponseWriter, r *http.Request) {
	g, err := h.svc.GetGroup(r.Context(), r.PathValue("id"), withMembers(r))
	h.respond(w, r, http.StatusOK, err, func() any { return groupBody(g, withMembers(r)) })
}

func (h *Handler) replaceGroup(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	in, err := ParseGroup(raw)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	g, err := h.svc.ReplaceGroup(r.Context(), r.PathValue("id"), in)
	h.respond(w, r, http.StatusOK, err, func() any { return groupBody(g, true) })
}

func (h *Handler) patchGroup(w http.ResponseWriter, r *http.Request) {
	ops, err := readPatch(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	g, err := h.svc.PatchGroup(r.Context(), r.PathValue("id"), ops)
	h.respond(w, r, http.StatusOK, err, func() any { return groupBody(g, true) })
}

func (h *Handler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, http.StatusNoContent, h.svc.DeleteGroup(r.Context(), r.PathValue("id")), nil)
}

// respond writes body() with status, or err.
func (h *Handler) respond(w http.ResponseWriter, r *http.Request, status int, err error, body func() any) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if body == nil {
		w.WriteHeader(status)
		return
	}
	h.write(w, status, body())
}

// fail writes err as a SCIM error; an unexpected one is logged and
// reported without detail.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *Error
	if !errors.As(err, &e) {
		var mb *http.MaxBytesError
		if errors.As(err, &mb) {
			e = errorf(http.StatusRequestEntityTooLarge, "", "the body is over %d bytes", maxBody)
		} else {
			h.log.ErrorContext(r.Context(), "scim request failed", "method", r.Method, "path", r.URL.Path, "error", err)
			e = errorf(http.StatusInternalServerError, "", "internal error")
		}
	}
	h.write(w, e.Status, errorBody(e))
}

func (h *Handler) write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func readBody(r *http.Request) (json.RawMessage, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if !json.Valid(raw) {
		return nil, errorf(400, "invalidSyntax", "the body is not JSON")
	}
	return raw, nil
}

func readPatch(r *http.Request) ([]PatchOp, error) {
	raw, err := readBody(r)
	if err != nil {
		return nil, err
	}
	var p struct {
		Operations []PatchOp `json:"Operations"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || len(p.Operations) == 0 {
		return nil, errorf(400, "invalidSyntax", "expected a %s with Operations", patchSchema)
	}
	return p.Operations, nil
}

// listParams reads filter, startIndex (1-based) and count (at most
// MaxPageSize).
func listParams(r *http.Request, schema string, allowed ...string) (Filter, int, int, error) {
	q := r.URL.Query()
	f, err := ParseFilter(q.Get("filter"), schema, allowed...)
	if err != nil {
		return nil, 0, 0, err
	}
	start, count := 1, MaxPageSize
	if v := q.Get("startIndex"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 1 {
			start = min(n, maxStartIndex)
		}
	}
	if v := q.Get("count"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, 0, 0, errorf(400, "invalidValue", "count must be a number")
		}
		count = min(max(n, 0), MaxPageSize)
	}
	return f, start, count, nil
}

// withMembers is false when the request leaves members out, as Entra ID
// does when looking a group up.
func withMembers(r *http.Request) bool {
	for _, a := range strings.Split(r.URL.Query().Get("excludedAttributes"), ",") {
		if attr(a, groupSchema) == "members" {
			return false
		}
	}
	return true
}

func listBody(res []any, total, start int) map[string]any {
	return map[string]any{"schemas": []string{listSchema}, "totalResults": total, "startIndex": start,
		"itemsPerPage": len(res), "Resources": res}
}

func errorBody(e *Error) map[string]any {
	b := map[string]any{"schemas": []string{errorSchema}, "status": strconv.Itoa(e.Status), "detail": e.Detail}
	if e.SCIMType != "" {
		b["scimType"] = e.SCIMType
	}
	return b
}

func meta(kind string, created, modified time.Time) map[string]string {
	return map[string]string{"resourceType": kind, "created": created.Format(time.RFC3339),
		"lastModified": modified.Format(time.RFC3339)}
}

func userBody(u User) map[string]any {
	b := map[string]any{"schemas": []string{userSchema}, "id": u.ID, "userName": u.UserName, "active": u.Active,
		"meta": meta("User", u.Created, u.Modified)}
	if u.ExternalID != "" {
		b["externalId"] = u.ExternalID
	}
	if u.DisplayName != "" {
		b["displayName"] = u.DisplayName
	}
	return b
}

func groupBody(g Group, members bool) map[string]any {
	b := map[string]any{"schemas": []string{groupSchema}, "id": g.ID, "displayName": g.DisplayName,
		"meta": meta("Group", g.Created, g.Modified)}
	if g.ExternalID != "" {
		b["externalId"] = g.ExternalID
	}
	if members {
		ms := make([]map[string]string, len(g.Members))
		for i, m := range g.Members {
			ms[i] = map[string]string{"value": m.ID, "display": m.UserName}
		}
		b["members"] = ms
	}
	return b
}
