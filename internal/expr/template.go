package expr

import (
	"fmt"
	"reflect"
	"strings"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	openDelim  = "${{"
	closeDelim = "}}"
)

// Template is a string with embedded ${{ <cel> }} expressions.
type Template struct {
	literals []string // len(literals) == len(programs)+1
	programs []*Program
}

// ParseTemplate compiles every ${{ }} expression in s. A string without
// expressions is a valid template that renders to itself.
func (e *Env) ParseTemplate(s string) (*Template, error) {
	t := &Template{}
	rest := s
	for {
		i := strings.Index(rest, openDelim)
		if i < 0 {
			t.literals = append(t.literals, rest)
			return t, nil
		}
		t.literals = append(t.literals, rest[:i])
		body, after, err := scanExpr(rest[i+len(openDelim):])
		if err != nil {
			return nil, fmt.Errorf("template at offset %d: %w", len(s)-len(rest)+i, err)
		}
		prg, err := e.Compile(strings.TrimSpace(body))
		if err != nil {
			return nil, fmt.Errorf("template: %w", err)
		}
		t.programs = append(t.programs, prg)
		rest = after
	}
}

// scanExpr returns the expression body up to the closing }} that is outside
// string literals and nested braces, and the text after it.
func scanExpr(s string) (body, rest string, err error) {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			switch c {
			case '\\':
				i++ // skip the escaped character
			case quote:
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '{':
			depth++
		case c == '}' && depth > 0:
			depth--
		case c == '}' && strings.HasPrefix(s[i:], closeDelim):
			if strings.TrimSpace(s[:i]) == "" {
				return "", "", fmt.Errorf("empty expression")
			}
			return s[:i], s[i+len(closeDelim):], nil
		}
	}
	return "", "", fmt.Errorf("unterminated %s", openDelim)
}

// Render evaluates every expression and concatenates the result. Strings are
// inserted as-is; other values are rendered as JSON.
func (t *Template) Render(vars Vars) (string, error) {
	return t.RenderEach(vars, func(_, out string) string { return out })
}

// RenderEach is Render with a hook: each expression's rendered text goes
// through wrap, which receives the expression's source.
func (t *Template) RenderEach(vars Vars, wrap func(src, out string) string) (string, error) {
	var b strings.Builder
	for i, lit := range t.literals {
		b.WriteString(lit)
		if i == len(t.programs) {
			break
		}
		v, err := t.programs[i].Eval(vars)
		if err != nil {
			return "", err
		}
		s, err := renderValue(v)
		if err != nil {
			return "", fmt.Errorf("render %q: %w", t.programs[i].src, err)
		}
		b.WriteString(wrap(t.programs[i].src, s))
	}
	return b.String(), nil
}

// Exprs returns the source of each expression, in order.
func (t *Template) Exprs() []string {
	out := make([]string, len(t.programs))
	for i, p := range t.programs {
		out[i] = p.src
	}
	return out
}

// HasExpressions reports whether the template contains any ${{ }}.
func (t *Template) HasExpressions() bool { return len(t.programs) > 0 }

func renderValue(v ref.Val) (string, error) {
	if s, ok := v.(types.String); ok {
		return string(s), nil
	}
	native, err := v.ConvertToNative(reflect.TypeFor[*structpb.Value]())
	if err != nil {
		return "", fmt.Errorf("convert %s: %w", v.Type(), err)
	}
	out, err := protojson.Marshal(native.(*structpb.Value))
	if err != nil {
		return "", fmt.Errorf("marshal: %w", err)
	}
	return string(out), nil
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
