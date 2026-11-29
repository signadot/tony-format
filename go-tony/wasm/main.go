//go:build js && wasm

// Command wasm is go-tony built for JavaScript (GOOS=js GOARCH=wasm). The npm
// package in the repository's wasm/ directory loads it and is its documented
// API; this is the other side of that boundary.
//
// Run, it sets one object on globalThis, under the name given as its first
// argument (the loader passes a fresh one), holding parse, encode, patch, match,
// trim, diff and reverse. Each takes its nodes as Tony text (a JS string) or as
// IR JSON ({ir: "<json>"}, docs/ir.md), and an options object, and answers an
// object: {ir: "<json>"} or {ir: null} for a node or none, {tony: "..."} for
// text, {matched, failures, explanation} for a match, or {error: "..."} when the
// call failed. A failure is a value, never a panic: a panic in a call is
// recovered and answered as its error, so the module stays usable after it.
//
// Options, all false when absent:
//
//	parse   {comments}   parse.ParseComments
//	encode  {comments}   encode.EncodeComments
//	patch   {comments}   mergeop.Comments
//	match   {explain}    tony.Explaining: also answer why
//	diff    {comments}   tony.DiffComments
//
// Nodes given as Tony text are read with comments when the call's options keep
// them (comments), and without otherwise; a caller that needs another reading
// parses first and passes IR.
//
// reverse is libdiff.Reverse, which the conformance runner holds go-tony to.
//
// Every operation is go-tony's, built unchanged, and what needs the host it runs
// on differs here: !pipe runs a command, and js/wasm has no processes, so a patch
// using it is refused with os/exec's error (exec: "<command>": executable file not
// found in $PATH); and the loader gives the program no environment, so getenv() in
// an expression (a !let's, say) answers "".
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"syscall/js"

	tony "github.com/signadot/tony-format/go-tony"
	"github.com/signadot/tony-format/go-tony/encode"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/libdiff"
	"github.com/signadot/tony-format/go-tony/mergeop"
	"github.com/signadot/tony-format/go-tony/parse"
)

func main() {
	name := "__tonyWasm"
	if len(os.Args) > 1 {
		name = os.Args[1]
	}
	api := js.Global().Get("Object").New()
	for fn, f := range map[string]func(args []js.Value) (map[string]any, error){
		"parse":   parseFn,
		"encode":  encodeFn,
		"patch":   patchFn,
		"match":   matchFn,
		"trim":    trimFn,
		"diff":    diffFn,
		"reverse": reverseFn,
	} {
		api.Set(fn, js.FuncOf(call(f)))
	}
	js.Global().Set(name, api)
	select {}
}

// call wraps f so that nothing but a value crosses back: an error is
// {error: message}, and so is a panic.
func call(f func(args []js.Value) (map[string]any, error)) func(js.Value, []js.Value) any {
	return func(_ js.Value, args []js.Value) (res any) {
		defer func() {
			if r := recover(); r != nil {
				res = map[string]any{"error": fmt.Sprintf("panic: %v", r)}
			}
		}()
		out, err := f(args)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		return out
	}
}

// arg is args[i], or undefined past the end.
func arg(args []js.Value, i int) js.Value {
	if i < len(args) {
		return args[i]
	}
	return js.Undefined()
}

// flag reads a boolean option; an absent options object or field is false.
func flag(opts js.Value, name string) bool {
	if opts.Type() != js.TypeObject {
		return false
	}
	return opts.Get(name).Truthy()
}

// node reads a node argument: Tony text, read with comments when comments is
// set, or {ir: "<json>"}.
func node(v js.Value, what string, comments bool) (*ir.Node, error) {
	switch v.Type() {
	case js.TypeString:
		n, err := parse.Parse([]byte(v.String()), parse.ParseComments(comments))
		if err != nil {
			return nil, err
		}
		return n, nil
	case js.TypeObject:
		if j := v.Get("ir"); j.Type() == js.TypeString {
			n := &ir.Node{}
			if err := json.Unmarshal([]byte(j.String()), n); err != nil {
				return nil, fmt.Errorf("%s: IR JSON: %w", what, err)
			}
			return n, nil
		}
	}
	return nil, fmt.Errorf("%s: want Tony text or {ir: string}, got %s", what, v.Type())
}

// irOut answers a node as IR JSON, and none as null.
func irOut(n *ir.Node) (map[string]any, error) {
	if n == nil {
		return map[string]any{"ir": nil}, nil
	}
	d, err := json.Marshal(n)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ir": string(d)}, nil
}

func parseFn(args []js.Value) (map[string]any, error) {
	text := arg(args, 0)
	if text.Type() != js.TypeString {
		return nil, fmt.Errorf("parse: want Tony text, got %s", text.Type())
	}
	n, err := parse.Parse([]byte(text.String()), parse.ParseComments(flag(arg(args, 1), "comments")))
	if err != nil {
		return nil, err
	}
	return irOut(n)
}

func encodeFn(args []js.Value) (map[string]any, error) {
	comments := flag(arg(args, 1), "comments")
	n, err := node(arg(args, 0), "encode", comments)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := encode.Encode(n, &buf, encode.EncodeComments(comments)); err != nil {
		return nil, err
	}
	return map[string]any{"tony": buf.String()}, nil
}

func patchFn(args []js.Value) (map[string]any, error) {
	comments := flag(arg(args, 2), "comments")
	doc, err := node(arg(args, 0), "patch: doc", comments)
	if err != nil {
		return nil, err
	}
	p, err := node(arg(args, 1), "patch: patch", comments)
	if err != nil {
		return nil, err
	}
	res, err := tony.Patch(doc, p, mergeop.Comments(comments))
	if err != nil {
		return nil, err
	}
	return irOut(res)
}

func matchFn(args []js.Value) (map[string]any, error) {
	doc, err := node(arg(args, 0), "match: doc", false)
	if err != nil {
		return nil, err
	}
	pat, err := node(arg(args, 1), "match: pattern", false)
	if err != nil {
		return nil, err
	}
	if !flag(arg(args, 2), "explain") {
		ok, err := tony.Match(doc, pat)
		if err != nil {
			return nil, err
		}
		return map[string]any{"matched": ok}, nil
	}
	var why tony.Explanation
	ok, err := tony.Match(doc, pat, tony.Explaining(&why))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"matched":     ok,
		"failures":    len(why.Failures),
		"explanation": why.String(),
	}, nil
}

func trimFn(args []js.Value) (map[string]any, error) {
	pat, err := node(arg(args, 0), "trim: match", false)
	if err != nil {
		return nil, err
	}
	doc, err := node(arg(args, 1), "trim: doc", false)
	if err != nil {
		return nil, err
	}
	return irOut(tony.Trim(pat, doc))
}

func diffFn(args []js.Value) (map[string]any, error) {
	comments := flag(arg(args, 2), "comments")
	a, err := node(arg(args, 0), "diff: from", comments)
	if err != nil {
		return nil, err
	}
	b, err := node(arg(args, 1), "diff: to", comments)
	if err != nil {
		return nil, err
	}
	return irOut(tony.DiffWith(a, b, tony.DiffComments(comments)))
}

func reverseFn(args []js.Value) (map[string]any, error) {
	d, err := node(arg(args, 0), "reverse", false)
	if err != nil {
		return nil, err
	}
	rev, err := libdiff.Reverse(d)
	if err != nil {
		return nil, err
	}
	return irOut(rev)
}
