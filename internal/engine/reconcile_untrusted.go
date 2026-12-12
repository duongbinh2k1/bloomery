package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/expr"
)

// ErrCodeUntrustedInScript fails a script node whose command would
// interpolate an untrusted input (ADR 0041).
const ErrCodeUntrustedInScript = "untrusted_input_in_script"

// untrustedTag delimits an untrusted input's value in an agent prompt.
const untrustedTag = "untrusted-input"

// inputRef matches a reference to the inputs variable: inputs.name,
// inputs['name'], inputs["name"], or inputs alone (the whole map).
var inputRef = regexp.MustCompile(`\binputs\b\s*(?:\.\s*([A-Za-z_][A-Za-z0-9_]*)|\[\s*(?:'([^']*)'|"([^"]*)")\s*\])?`)

// untrustedRefs returns the untrusted inputs expression src reads, sorted;
// reading inputs as a whole reads them all. A match inside a string
// literal counts too: marking more than needed is the safe side.
func untrustedRefs(src string, untrusted []string) []string {
	if len(untrusted) == 0 {
		return nil
	}
	var out []string
	for _, m := range inputRef.FindAllStringSubmatch(src, -1) {
		name := m[1] + m[2] + m[3]
		if name == "" {
			return slices.Clone(untrusted)
		}
		if slices.Contains(untrusted, name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// tagInText matches an opening or closing untrusted-input tag, in any case,
// so a value cannot end its block or open a fake one.
var tagInText = regexp.MustCompile(`(?i)<(/?\s*` + untrustedTag + `)`)

// wrapUntrusted puts an untrusted value in a block the runner's system
// prompt tells the agent to treat as data (ADR 0041).
func wrapUntrusted(names []string, source, value string) string {
	value = tagInText.ReplaceAllString(value, "&lt;$1")
	return fmt.Sprintf("\n<%s name=%q source=%q>\n%s\n</%s>\n", untrustedTag, strings.Join(names, ","), source, value, untrustedTag)
}

// renderPrompt renders an agent prompt, wrapping each expression that reads
// an untrusted input; marked reports whether any was.
func (b *builder) renderPrompt(tmpl string, vars expr.Vars) (out string, marked bool, e *Error) {
	t, e := b.parse(tmpl)
	if e != nil {
		return "", false, e
	}
	untrusted := b.snap.UntrustedInputs
	out, err := t.RenderEach(vars, func(src, s string) string {
		names := untrustedRefs(src, untrusted)
		if len(names) == 0 {
			return s
		}
		marked = true
		return wrapUntrusted(names, b.snap.Source, s)
	})
	if err != nil {
		return "", false, &Error{Code: ErrCodeExpression, Message: err.Error()}
	}
	return out, marked, nil
}

// checkScript refuses a script command template that reads an untrusted
// input: interpolated into a shell command, the value would be code.
func (b *builder) checkScript(tmpl string) *Error {
	t, e := b.parse(tmpl)
	if e != nil {
		return e
	}
	var names []string
	for _, src := range t.Exprs() {
		for _, n := range untrustedRefs(src, b.snap.UntrustedInputs) {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	return &Error{Code: ErrCodeUntrustedInScript, Message: fmt.Sprintf(
		"the script's command reads inputs %s, which come from a run started by %s; text written outside the organization is never put in a shell command (ADR 0041): pass it to an agent node instead",
		strings.Join(names, ", "), b.snap.Source)}
}
