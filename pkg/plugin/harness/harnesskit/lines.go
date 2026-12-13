package harnesskit

import (
	"bytes"
	"encoding/json"
	"strings"
)

// MaxLine bounds one JSONL event; longer lines (large tool output) are
// skipped, never buffered whole.
const MaxLine = 1 << 20

// Lines is an io.Writer that splits a CLI's standard output into lines and
// calls Event with each one that is a JSON object, as the output comes, so
// a long session needs no memory. Lines longer than MaxLine are skipped.
// Call Flush when the CLI has exited, for a last line without a newline.
type Lines struct {
	Event func(obj map[string]any)
	// Objects counts the JSON objects read; zero means the CLI printed no
	// events.
	Objects int

	line bytes.Buffer
	skip bool
}

func (l *Lines) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if !l.skip {
			if l.line.Len()+len(chunk) > MaxLine {
				l.skip = true
				l.line.Reset()
			} else {
				l.line.Write(chunk)
			}
		}
		if i < 0 {
			break
		}
		l.end()
		p = p[i+1:]
	}
	return n, nil
}

// Flush reads a last line that has no newline.
func (l *Lines) Flush() {
	if l.line.Len() > 0 || l.skip {
		l.end()
	}
}

func (l *Lines) end() {
	if !l.skip {
		var obj map[string]any
		if json.Unmarshal(bytes.TrimSpace(l.line.Bytes()), &obj) == nil && obj != nil {
			l.Objects++
			if l.Event != nil {
				l.Event(obj)
			}
		}
	}
	l.line.Reset()
	l.skip = false
}

// Lookup follows a dotted path through nested objects.
func Lookup(obj map[string]any, p string) (any, bool) {
	var cur any = obj
	for _, k := range strings.Split(p, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[k]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// String is the string at path p, or "".
func String(obj map[string]any, p string) string {
	v, _ := Lookup(obj, p)
	s, _ := v.(string)
	return s
}

// Number is the non-negative number at path p, or 0.
func Number(obj map[string]any, p string) float64 {
	v, _ := Lookup(obj, p)
	n, _ := v.(float64)
	if n < 0 {
		return 0
	}
	return n
}
