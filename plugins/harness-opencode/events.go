package harnessopencode

import (
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

// maxErrors and maxErrorLen bound the error messages kept for the log.
const (
	maxErrors   = 5
	maxErrorLen = 300
)

// events reads `opencode run --format json` output, one event per line
// with the session id on each:
//
//	{"type":"step_finish","sessionID":"ses_..","part":{"tokens":{"input":..,"output":..,"reasoning":..,
//	  "cache":{"read":..,"write":..}},"cost":..}}
//	{"type":"tool_use","part":{"tool":"bash","state":{"status":"error","error":"The user has specified a rule which prevents ..."}}}
//	{"type":"error","error":{"name":"..","data":{"message":".."}}}
//
// tokens.input excludes the cache, so cache reads and writes are added;
// cost is what OpenCode priced (0 for a model without prices).
type events struct {
	lines     *harnesskit.Lines
	sessionID string
	usage     harness.Usage
	failed    bool
	denied    int
	errors    []string
	// budgetRefused: an error event carried the model gateway's refusal of
	// a spent key. OpenCode prints the provider's message, e.g. LiteLLM's
	// "Budget has been exceeded! ..." (checked with OpenCode 1.19.6, ADR
	// 0073).
	budgetRefused bool
}

func newEvents() *events {
	e := &events{}
	e.lines = &harnesskit.Lines{Event: e.event}
	return e
}

func (e *events) event(obj map[string]any) {
	if e.sessionID == "" {
		e.sessionID = harnesskit.String(obj, "sessionID")
	}
	switch harnesskit.String(obj, "type") {
	case "step_finish":
		n := func(p string) int64 { return int64(harnesskit.Number(obj, "part.tokens."+p)) }
		e.usage.InputTokens += n("input") + n("cache.read") + n("cache.write")
		e.usage.OutputTokens += n("output") + n("reasoning")
		e.usage.CostUSD += harnesskit.Number(obj, "part.cost")
	case "tool_use":
		if harnesskit.String(obj, "part.state.status") == "error" &&
			strings.Contains(harnesskit.String(obj, "part.state.error"), "specified a rule which prevents") {
			e.denied++
		}
	case "error":
		e.failed = true
		msg := harnesskit.String(obj, "error.data.message")
		if msg == "" {
			msg = harnesskit.String(obj, "error.message")
		}
		if msg == "" {
			msg = harnesskit.String(obj, "error.name")
		}
		if harness.BudgetRefusal(msg) {
			e.budgetRefused = true
		}
		if len(msg) > maxErrorLen {
			msg = msg[:maxErrorLen] + "..."
		}
		if msg != "" && len(e.errors) < maxErrors {
			e.errors = append(e.errors, msg)
		}
	}
}
