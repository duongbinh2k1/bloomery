package expr

import (
	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	"github.com/duongbinh2k1/bloomery/pkg/glob"
)

// touchesFunction declares touches(changes, glob): true when a changed
// path matches the glob, or when the list was truncated, so a path cannot
// hide behind thousands of others (ADR 0046). changes is a node's
// `changes` ({files, truncated, ...}); the glob uses the protected-path
// syntax, `**` spanning directories.
func touchesFunction() cel.EnvOption {
	return cel.Function("touches",
		cel.Overload("touches_dyn_string", []*cel.Type{cel.DynType, cel.StringType}, cel.BoolType,
			cel.BinaryBinding(touches)))
}

func touches(changes, pattern ref.Val) ref.Val {
	p, ok := pattern.Value().(string)
	if !ok || !glob.Valid(p) {
		return types.NewErr("touches: %v is not a valid glob", pattern.Value())
	}
	m, ok := changes.(traits.Mapper)
	if !ok {
		return types.NewErr("touches: the first argument must be a node's changes")
	}
	if t, found := m.Find(types.String("truncated")); found && t == types.True {
		return types.True
	}
	files, found := m.Find(types.String("files"))
	if !found {
		return types.NewErr("touches: the first argument must be a node's changes")
	}
	list, ok := files.(traits.Lister)
	if !ok {
		return types.NewErr("touches: changes.files must be a list")
	}
	for it := list.Iterator(); it.HasNext() == types.True; {
		v := it.Next().Value()
		f, ok := v.(string)
		if !ok {
			return types.NewErr("touches: changes.files holds a %T", v)
		}
		if glob.Match(p, f) {
			return types.True
		}
	}
	return types.False
}
