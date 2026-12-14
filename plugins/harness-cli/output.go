package harnesscli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

// maxTail bounds what is kept of json output: its last object.
const maxTail = 4 << 20

// parsed is what the harness read from the CLI's output.
type parsed struct {
	sessionID string
	usage     harness.Usage
	failed    bool
	// budgetRefused: an event the profile counts as a failure carries the
	// model gateway's refusal of a spent key (ADR 0073).
	budgetRefused bool
	// objects counts the JSON objects read; zero means the CLI printed no
	// result.
	objects int
}

// collector is the CLI's stdout. For jsonl it reads events as they come,
// so a long session needs no memory; for json it keeps the tail.
type collector struct {
	out   Output
	tail  bytes.Buffer
	lines *harnesskit.Lines
	res   parsed
}

func (c *collector) Write(p []byte) (int, error) {
	switch c.out.Format {
	case formatJSONL:
		if c.lines == nil {
			c.lines = &harnesskit.Lines{Event: c.event}
		}
		return c.lines.Write(p)
	case formatJSON:
		c.tail.Write(p)
		if extra := c.tail.Len() - maxTail; extra > 0 {
			c.tail.Next(extra)
		}
	}
	return len(p), nil
}

// event reads one JSONL event.
func (c *collector) event(obj map[string]any) {
	c.res.objects++
	if c.res.sessionID == "" {
		c.res.sessionID = first(obj, c.out.SessionID)
	}
	c.add(obj)
}

func (c *collector) add(obj map[string]any) {
	c.res.usage.InputTokens += int64(sum(obj, c.out.InputTokens))
	c.res.usage.OutputTokens += int64(sum(obj, c.out.OutputTokens))
	c.res.usage.CostUSD += sum(obj, c.out.CostUSD)
	if failed(obj, c.out.Failure) {
		c.res.failed = true
		if b, err := json.Marshal(obj); err == nil && harness.BudgetRefusal(string(b)) {
			c.res.budgetRefused = true
		}
	}
}

// result finishes reading and returns what was found.
func (c *collector) result() (parsed, error) {
	switch c.out.Format {
	case formatJSONL:
		if c.lines != nil {
			c.lines.Flush()
		}
	case formatJSON:
		obj, err := lastObject(c.tail.Bytes())
		if err != nil {
			return c.res, err
		}
		c.res.objects = 1
		c.res.sessionID = first(obj, c.out.SessionID)
		c.add(obj)
	}
	return c.res, nil
}

// lastObject reads the last JSON object printed, tolerating log lines
// before it.
func lastObject(b []byte) (map[string]any, error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, fmt.Errorf("the CLI printed no result")
	}
	var obj map[string]any
	if json.Unmarshal(b, &obj) == nil {
		return obj, nil
	}
	for i := bytes.LastIndex(b, []byte("\n{")); i >= 0; i = bytes.LastIndex(b[:i], []byte("\n{")) {
		if json.Unmarshal(b[i+1:], &obj) == nil {
			return obj, nil
		}
	}
	return nil, fmt.Errorf("unexpected output: no JSON object at the end")
}

func first(obj map[string]any, paths []string) string {
	for _, p := range paths {
		if v, ok := harnesskit.Lookup(obj, p); ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func sum(obj map[string]any, paths []string) float64 {
	var total float64
	for _, p := range paths {
		if v, ok := harnesskit.Lookup(obj, p); ok {
			if n, ok := v.(float64); ok && n > 0 {
				total += n
			}
		}
	}
	return total
}

func failed(obj map[string]any, checks []string) bool {
	for _, c := range checks {
		p, want, eq := strings.Cut(c, "=")
		v, ok := harnesskit.Lookup(obj, p)
		if !ok {
			continue
		}
		if eq {
			if s, ok := v.(string); ok && s == want {
				return true
			}
			continue
		}
		if truthy(v) {
			return true
		}
	}
	return false
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case map[string]any:
		return len(x) > 0
	case []any:
		return len(x) > 0
	default:
		return false
	}
}
