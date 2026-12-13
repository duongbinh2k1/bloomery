// Package litellmtest is an in-memory stand-in for the LiteLLM admin API
// (/key/generate, /key/info, /key/delete, /spend/logs, /model_group/info),
// for tests without a proxy. Like LiteLLM it keeps deleted keys and their
// spend logs, and can hold spend back as LiteLLM's batched writes do.
package litellmtest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"
)

// Key is what the fake remembers about a virtual key.
type Key struct {
	Value     string
	Token     string
	Models    []string
	MaxBudget *float64
	Duration  string
	Metadata  map[string]string
	// Spend is the recorded spend; /key/info stops counting it once the
	// key is deleted, as LiteLLM does.
	Spend   float64
	Deleted bool
	// spendAtDelete is what /key/info reports for a deleted key.
	spendAtDelete float64
	logs          []float64
	held          []float64
}

// Fake is a fake LiteLLM proxy.
type Fake struct {
	*httptest.Server
	master string
	mu     sync.Mutex
	keys   map[string]*Key // by token
	// FailNext makes the next n admin calls answer HTTP 500.
	FailNext int
	// FailDeletes makes the next n /key/delete calls answer HTTP 500.
	FailDeletes int
	// Providers are the providers of each model group, for
	// /model_group/info.
	Providers map[string][]string
	// HoldSpend keeps AddSpend's spend unrecorded until Flush, as
	// LiteLLM's batched spend writes do.
	HoldSpend bool
}

// New starts a fake that accepts master as the admin key.
func New(master string) *Fake {
	f := &Fake{master: master, keys: map[string]*Key{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /key/generate", f.generate)
	mux.HandleFunc("GET /key/info", f.info)
	mux.HandleFunc("POST /key/delete", f.delete)
	mux.HandleFunc("GET /spend/logs", f.spendLogs)
	mux.HandleFunc("GET /model_group/info", f.modelGroup)
	f.Server = httptest.NewServer(f.auth(mux))
	return f
}

// Keys returns copies of the live (not deleted) keys.
func (f *Fake) Keys() []Key {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Key, 0, len(f.keys))
	for _, k := range f.keys {
		if !k.Deleted {
			out = append(out, *k)
		}
	}
	return out
}

// AddSpend records one model call's spend on the live key with the given
// secret value, or holds it until Flush when HoldSpend is set.
func (f *Fake) AddSpend(value string, usd float64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.keys {
		if k.Value == value && !k.Deleted {
			if f.HoldSpend {
				k.held = append(k.held, usd)
			} else {
				k.record(usd)
			}
			return true
		}
	}
	return false
}

// Flush records the held spend of every key, deleted ones too, as
// LiteLLM's next batch write would.
func (f *Fake) Flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.keys {
		for _, usd := range k.held {
			k.record(usd)
		}
		k.held = nil
	}
}

func (k *Key) record(usd float64) {
	k.Spend += usd
	k.logs = append(k.logs, usd)
}

func (f *Fake) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.master {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		fail := f.FailNext > 0
		if fail {
			f.FailNext--
		}
		f.mu.Unlock()
		if fail {
			http.Error(w, `{"error":"injected"}`, http.StatusInternalServerError)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (f *Fake) generate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Models    []string          `json:"models"`
		MaxBudget *float64          `json:"max_budget"`
		Duration  string            `json:"duration"`
		Metadata  map[string]string `json:"metadata"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	value := "sk-" + hex.EncodeToString(b)
	sum := sha256.Sum256([]byte(value))
	k := &Key{Value: value, Token: hex.EncodeToString(sum[:]), Models: req.Models, MaxBudget: req.MaxBudget,
		Duration: req.Duration, Metadata: req.Metadata}
	f.mu.Lock()
	f.keys[k.Token] = k
	f.mu.Unlock()
	resp := map[string]any{"key": k.Value, "token": k.Token}
	if d, err := time.ParseDuration(req.Duration); err == nil {
		resp["expires"] = time.Now().Add(d).UTC().Format(time.RFC3339Nano)
	}
	writeJSON(w, resp)
}

func (f *Fake) modelGroup(w http.ResponseWriter, r *http.Request) {
	group := r.URL.Query().Get("model_group")
	f.mu.Lock()
	ps, ok := f.Providers[group]
	f.mu.Unlock()
	data := []map[string]any{}
	if ok {
		data = append(data, map[string]any{"model_group": group, "providers": ps})
	}
	writeJSON(w, map[string]any{"data": data})
}

func (f *Fake) info(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	k, ok := f.keys[r.URL.Query().Get("key")]
	var spend float64
	switch {
	case ok && k.Deleted:
		spend = k.spendAtDelete
	case ok:
		spend = k.Spend
	}
	f.mu.Unlock()
	if !ok {
		http.Error(w, `{"error":"key not found"}`, http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"key": r.URL.Query().Get("key"), "info": map[string]any{"spend": spend}})
}

func (f *Fake) delete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Keys []string `json:"keys"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	if f.FailDeletes > 0 {
		f.FailDeletes--
		f.mu.Unlock()
		http.Error(w, `{"error":"injected"}`, http.StatusInternalServerError)
		return
	}
	var deleted []string
	for _, t := range req.Keys {
		if k, ok := f.keys[t]; ok && !k.Deleted {
			k.Deleted, k.spendAtDelete = true, k.Spend
			deleted = append(deleted, t)
		}
	}
	f.mu.Unlock()
	if len(deleted) == 0 {
		http.Error(w, `{"error":"keys not found"}`, http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"deleted_keys": deleted})
}

// spendLogs lists a key's recorded requests, deleted key or not; an
// unknown key has none.
func (f *Fake) spendLogs(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	out := []map[string]any{}
	if k, ok := f.keys[r.URL.Query().Get("api_key")]; ok {
		for _, usd := range k.logs {
			out = append(out, map[string]any{"api_key": k.Token, "spend": usd, "prompt_tokens": 10, "completion_tokens": 5})
		}
	}
	f.mu.Unlock()
	writeJSON(w, out)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
