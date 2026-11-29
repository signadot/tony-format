package eval

import (
	"github.com/signadot/tony-format/go-tony/internal/expand"
	"github.com/signadot/tony-format/go-tony/ir"
)

// The expression engine is internal/expand, so that mergeop's !let can expand its
// bindings without importing this package and the operations it registers
// (y0negsbdh12krhva1dng). What follows is that engine's API, which is this package's
// as it always was.

// EvalOptions configures expression evaluation behavior.
type EvalOptions struct {
	// ParameterizedDefs is the set of definition names that have parameters.
	// When an identifier matches one of these names, it gets transformed to
	// a zero-arg function call. This allows .[array] to automatically call
	// array() to get the base definition when array is defined as array(t).
	ParameterizedDefs map[string]bool

	// Node is the current node being evaluated. When set, script functions
	// like getpath(), whereami(), listpath(), and getenv() become available
	// in .[...] expressions. The node's Root() is used to resolve paths.
	Node *ir.Node

	// DisableBuiltins names functions an expression may not call, expr-lang's
	// builtins and this package's alike. An embedder that expands a string more
	// than once and needs the same text each time disables now()
	// (xxn12a3gh12krfg8x5n0).
	DisableBuiltins []string

	// Composite says how an object or a list is written into a string: its JSON,
	// which is the default; its tony; or not at all.
	Composite CompositeForm
}

// engine is opts as the engine takes them: the same fields, so a conversion.
func (opts *EvalOptions) engine() *expand.EvalOptions {
	return (*expand.EvalOptions)(opts)
}

// CompositeForm is how an object or a list is written into a string
// (EvalOptions.Composite). A string that is one .[...] is not written into
// anything, and keeps its value whatever this says.
type CompositeForm = expand.CompositeForm

const (
	// CompositeJSON writes a composite as its JSON.
	CompositeJSON = expand.CompositeJSON
	// CompositeTony writes a composite as its tony, on one line: {x: 1}, [1 2].
	CompositeTony = expand.CompositeTony
	// CompositeRefuse writes no composite: the expansion is an error.
	CompositeRefuse = expand.CompositeRefuse
)

func ExpandEnv(node *ir.Node, env Env) error {
	return expand.ExpandEnv(node, env)
}

// GetRaw answers the expression of a reference: v is .[ then an expression closed by
// its last character, and the answer is that expression as the evaluator gets it,
// escapes undone, the same text a $[...] in a string gives it. Anything else is
// not a reference, ".[a] and .[b]" included, and answers "" (8e7xghg3h12krsd5x5n0).
// A newline at the end is a block scalar's, not the author's, and is not counted.
// Example: GetRaw(".[number]") returns "number".
func GetRaw(v string) string {
	return expand.GetRaw(v)
}

func ExpandIR(node *ir.Node, env map[string]any) (*ir.Node, error) {
	return expand.ExpandIR(node, env)
}

// ExpandIRWithOptions expands an IR node with optional evaluation options.
// This is the main entry point for schema evaluation where parameterized
// definition auto-calling is needed.
func ExpandIRWithOptions(node *ir.Node, env map[string]any, opts *EvalOptions) (*ir.Node, error) {
	return expand.ExpandIRWithOptions(node, env, opts.engine())
}

func ExpandLineComment(node *ir.Node, env Env) error {
	return expand.ExpandLineComment(node, env)
}

// ExpandString expands the $[...] expressions in a string. A .[ in a string is text:
// .[...] is a reference only as a whole value, which ExpandIR replaces with the value
// (8e7xghg3h12krsd5x5n0).
//
// Expressions are evaluated using expr-lang against the provided environment. An
// expression ends at the ] that closes it: a [ opened inside it is closed by its own ],
// and a ] in a quoted string closes nothing, so items[5] and m["]"] are written as they
// are. Within expressions, backslash escaping is supported:
//   - \] → literal ] (does not close the expression)
//   - \\ → literal \
//   - \x → x (for any character x)
//
// Outside an expression, $$[ is a literal $[; $$ before anything else is as written.
//
// If an expression is not closed with an unescaped ], the text is treated
// as a literal string rather than an expression.
func ExpandString(v string, env map[string]any) (string, error) {
	return expand.ExpandString(v, env)
}

// ExpandStringWithOptions expands the expressions in v as ExpandString does, under opts.
// A v that is one reference, .[...] and nothing else, answers its value's text.
func ExpandStringWithOptions(v string, env map[string]any, opts *EvalOptions) (string, error) {
	return expand.ExpandStringWithOptions(v, env, opts.engine())
}

func MarshalJSON(node *ir.Node) ([]byte, error) {
	return expand.MarshalJSON(node)
}

func FromAny(v any) (*ir.Node, error) {
	return expand.FromAny(v)
}

func ToAny(node *ir.Node) any {
	return expand.ToAny(node)
}

func EnvToMapAny(env map[string]*ir.Node) map[string]any {
	return expand.EnvToMapAny(env)
}

func MapAnyToIR(ma map[string]any) (*ir.Node, error) {
	return expand.MapAnyToIR(ma)
}
