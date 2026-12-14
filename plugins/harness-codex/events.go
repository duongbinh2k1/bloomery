package harnesscodex

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

// maxAnswer bounds the final answer kept for outputs.
const maxAnswer = 1 << 20

// events reads `codex exec --json` output:
//
//	{"type":"thread.started","thread_id":"..."}
//	{"type":"item.completed","item":{"type":"agent_message","text":"..."}}
//	{"type":"turn.completed","usage":{"input_tokens":..,"cached_input_tokens":..,"output_tokens":..}}
//	{"type":"turn.failed","error":{"message":"..."}}
//
// A gateway that refuses a spent key fails the turn with its message, e.g.
// "unexpected status 422 Unprocessable Entity: Budget has been exceeded!
// ..." from LiteLLM (checked with Codex 0.177.4, ADR 0073).
//
// `type: error` events are reconnects and warnings the run survives, so
// only turn.failed fails it (ADR 0072). input_tokens includes the cached
// ones and output_tokens the reasoning ones.
type events struct {
	lines    *harnesskit.Lines
	threadID string
	input    int64
	cached   int64
	output   int64
	failed   bool
	// failure is the message of the turn that failed: why the run
	// stopped, e.g. the gateway refusing a spent key (ADR 0073).
	failure string
	// answer is the last agent message.
	answer string
}

func newEvents() *events {
	e := &events{}
	e.lines = &harnesskit.Lines{Event: e.event}
	return e
}

func (e *events) event(obj map[string]any) {
	switch harnesskit.String(obj, "type") {
	case "thread.started":
		if e.threadID == "" {
			e.threadID = harnesskit.String(obj, "thread_id")
		}
	case "turn.completed":
		e.input += int64(harnesskit.Number(obj, "usage.input_tokens"))
		e.cached += int64(harnesskit.Number(obj, "usage.cached_input_tokens"))
		e.output += int64(harnesskit.Number(obj, "usage.output_tokens"))
	case "turn.failed":
		e.failed = true
		e.failure = harnesskit.String(obj, "error.message")
	case "item.completed":
		if harnesskit.String(obj, "item.type") == "agent_message" {
			if t := harnesskit.String(obj, "item.text"); len(t) <= maxAnswer {
				e.answer = t
			}
		}
	}
}

// usage is what the run used, priced when the model has prices.
func (e *events) usage(p *harnesskit.Pricing) harness.Usage {
	u := harness.Usage{InputTokens: e.input, OutputTokens: e.output}
	if p != nil {
		u.CostUSD = p.Cost(e.input, e.cached, e.output)
	}
	return u
}

// outputs reads the final answer, which --output-schema made a JSON object.
// An answer that is not one leaves outputs to .bloomery/outputs.json.
func (e *events) outputs(w io.Writer) map[string]any {
	var out map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(e.answer)), &out); err != nil || out == nil {
		if w != nil {
			_, _ = fmt.Fprintln(w, "codex: the final answer is not a JSON object; outputs come from .bloomery/outputs.json")
		}
		return nil
	}
	return out
}
