// Package expr provides the CEL environment and ${{ }} templates (DESIGN §8.3).
//
// Evaluation is pure: the current time and artifacts are passed in Vars, so
// expressions can run inside the engine's reconcile without I/O.
package expr

import (
	"errors"
	"fmt"
	"reflect"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/parser"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	// MaxExpressionLength bounds the source size of one expression.
	MaxExpressionLength = 4096
	// CostLimit bounds the runtime cost of one evaluation (CEL cost units).
	CostLimit = 100_000

	nowVar       = "__now"
	artifactsVar = "__artifacts"
)

// Context selects which variables an expression may use.
type Context int

const (
	// ContextNode is any node field: inputs, run, nodes, feedback, now(), artifact().
	ContextNode Context = iota
	// ContextForeach adds item and index (foreach templates).
	ContextForeach
	// ContextWait adds signal (a wait node's match).
	ContextWait
	// ContextTrigger is a workflow trigger's input template (ADR 0029):
	// only issue, since no run exists yet.
	ContextTrigger
)

// Vars are the values an expression is evaluated against.
type Vars struct {
	Inputs map[string]any
	// Run holds id, branch, triggeredBy and commit (the run branch head, ADR 0035).
	Run map[string]any
	// Nodes maps a node key to {outputs, artifacts, status} of its latest visit.
	Nodes map[string]any
	// Feedback is the reviewers' comments after a rejection, "" otherwise.
	Feedback string
	// Artifacts maps an artifact name to {path, sha256, ...} for artifact(name).
	Artifacts map[string]any
	Now       time.Time
	Item      any
	Index     int64
	Signal    map[string]any
	// Issue is the issue a trigger fired on (ContextTrigger).
	Issue map[string]any
}

// Env compiles expressions for one Context.
type Env struct {
	cel *cel.Env
	ctx Context
}

// NewEnv returns an environment for ctx.
func NewEnv(ctx Context) (*Env, error) {
	if ctx == ContextTrigger {
		env, err := cel.NewEnv(cel.Variable("issue", cel.MapType(cel.StringType, cel.DynType)),
			cel.ParserExpressionSizeLimit(MaxExpressionLength))
		if err != nil {
			return nil, fmt.Errorf("create cel env: %w", err)
		}
		return &Env{cel: env, ctx: ctx}, nil
	}
	opts := []cel.EnvOption{
		cel.Variable("inputs", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("run", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("nodes", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("feedback", cel.StringType),
		cel.Variable(nowVar, cel.TimestampType),
		cel.Variable(artifactsVar, cel.MapType(cel.StringType, cel.DynType)),
		cel.Macros(
			// now() reads the time passed in Vars, keeping evaluation pure.
			parser.NewGlobalMacro("now", 0, func(eh parser.ExprHelper, _ ast.Expr, _ []ast.Expr) (ast.Expr, *common.Error) {
				return eh.NewIdent(nowVar), nil
			}),
			// artifact(name) looks the artifact up in Vars.Artifacts.
			parser.NewGlobalMacro("artifact", 1, func(eh parser.ExprHelper, _ ast.Expr, args []ast.Expr) (ast.Expr, *common.Error) {
				return eh.NewCall("_[_]", eh.NewIdent(artifactsVar), args[0]), nil
			}),
		),
		cel.ParserExpressionSizeLimit(MaxExpressionLength),
		touchesFunction(),
	}
	switch ctx {
	case ContextNode:
	case ContextForeach:
		opts = append(opts, cel.Variable("item", cel.DynType), cel.Variable("index", cel.IntType))
	case ContextWait:
		opts = append(opts, cel.Variable("signal", cel.MapType(cel.StringType, cel.DynType)))
	default:
		return nil, fmt.Errorf("unknown expression context %d", ctx)
	}
	env, err := cel.NewEnv(opts...)
	if err != nil {
		return nil, fmt.Errorf("create cel env: %w", err)
	}
	return &Env{cel: env, ctx: ctx}, nil
}

// Program is a compiled, type-checked expression.
type Program struct {
	src string
	prg cel.Program
}

// Compile parses and type-checks expr.
func (e *Env) Compile(expr string) (*Program, error) {
	checked, iss := e.cel.Compile(expr)
	if iss.Err() != nil {
		return nil, fmt.Errorf("compile %q: %w", expr, iss.Err())
	}
	return e.program(expr, checked)
}

// CompileBool compiles expr and requires it to produce a bool (or dyn).
func (e *Env) CompileBool(expr string) (*Program, error) {
	checked, iss := e.cel.Compile(expr)
	if iss.Err() != nil {
		return nil, fmt.Errorf("compile %q: %w", expr, iss.Err())
	}
	if t := checked.OutputType(); !t.IsExactType(cel.BoolType) && !t.IsExactType(cel.DynType) {
		return nil, fmt.Errorf("compile %q: must evaluate to bool, got %s", expr, t)
	}
	return e.program(expr, checked)
}

func (e *Env) program(src string, checked *cel.Ast) (*Program, error) {
	prg, err := e.cel.Program(checked, cel.CostLimit(CostLimit))
	if err != nil {
		return nil, fmt.Errorf("program %q: %w", src, err)
	}
	return &Program{src: src, prg: prg}, nil
}

// ErrCostLimit is returned when an evaluation exceeds CostLimit.
var ErrCostLimit = errors.New("expression exceeded its cost limit")

// Eval evaluates the program against vars.
func (p *Program) Eval(vars Vars) (ref.Val, error) {
	act := map[string]any{
		"inputs":     orEmpty(vars.Inputs),
		"run":        orEmpty(vars.Run),
		"nodes":      orEmpty(vars.Nodes),
		"feedback":   vars.Feedback,
		nowVar:       vars.Now,
		artifactsVar: orEmpty(vars.Artifacts),
		"item":       vars.Item,
		"index":      vars.Index,
		"signal":     orEmpty(vars.Signal),
		"issue":      orEmpty(vars.Issue),
	}
	out, _, err := p.prg.Eval(act)
	if err != nil {
		if containsFold(err.Error(), "cost limit exceeded") {
			return nil, fmt.Errorf("evaluate %q: %w", p.src, ErrCostLimit)
		}
		return nil, fmt.Errorf("evaluate %q: %w", p.src, err)
	}
	return out, nil
}

// EvalBool evaluates a program compiled with CompileBool.
func (p *Program) EvalBool(vars Vars) (bool, error) {
	out, err := p.Eval(vars)
	if err != nil {
		return false, err
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("evaluate %q: got %s, want bool", p.src, out.Type())
	}
	return b, nil
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// EvalList evaluates a program to a list of JSON values (a foreach node's
// items): numbers become float64, maps map[string]any.
func (p *Program) EvalList(vars Vars) ([]any, error) {
	out, err := p.Eval(vars)
	if err != nil {
		return nil, err
	}
	native, err := out.ConvertToNative(reflect.TypeFor[*structpb.Value]())
	if err != nil {
		return nil, fmt.Errorf("evaluate %q: got %s, want a list", p.src, out.Type())
	}
	list, ok := native.(*structpb.Value).AsInterface().([]any)
	if !ok {
		return nil, fmt.Errorf("evaluate %q: got %s, want a list", p.src, out.Type())
	}
	return list, nil
}
