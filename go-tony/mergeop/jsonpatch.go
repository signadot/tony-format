package mergeop

import (
	"fmt"

	"github.com/signadot/tony-format/go-tony/debug"
	"github.com/signadot/tony-format/go-tony/internal/expand"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/libdiff"
	"github.com/signadot/tony-format/go-tony/parse"

	jsonpatch "github.com/evanphx/json-patch"
)

var jPatchSym = &jPatchSymbol{patchName: jPatchName}

func JSONPatch() Symbol {
	return jPatchSym
}

const (
	jPatchName patchName = "json-patch"
)

type jPatchSymbol struct {
	patchName
}

func (s jPatchSymbol) Instance(child *ir.Node, args []string) (Op, error) {
	if len(args) != 0 {
		return nil, fmt.Errorf("%s op has no args, got %v", s, args)
	}
	d, err := expand.MarshalJSON(child)
	if err != nil {
		return nil, err
	}
	ops, err := jsonpatch.DecodePatch(d)
	if err != nil {
		return nil, err
	}
	return &jPatchOp{ops: ops, patchOp: patchOp{op: op{name: s.patchName, child: child}}}, nil
}

type jPatchOp struct {
	patchOp
	ops jsonpatch.Patch
}

// TODO make this native *ir.Node to preserve comments
func (jp jPatchOp) Patch(doc *ir.Node, ctx *OpContext, mf MatchFunc, pf PatchFunc, _ libdiff.DiffFunc) (*ir.Node, error) {
	if debug.Op() {
		debug.Logf("jsonpatch op called on %s\n", doc.Path())
	}
	d, err := expand.MarshalJSON(doc)
	if err != nil {
		return nil, err
	}
	jOut, err := applyJSONPatch(jp.ops, d)
	if err != nil {
		return nil, err
	}
	yOut, err := parse.Parse(jOut)
	if err != nil {
		return nil, err
	}
	return yOut, nil
}

// applyJSONPatch applies ops to the JSON document d, answering as an error what
// the library panics on. evanphx/json-patch v0.5.2 panics on shapes a patch can
// hold: an add into a null document (a nil map), a test with no value of a key
// the document lacks (a nil dereference), a negative index read rather than
// added or removed. A patch is input, and a process taken down by one is a
// defect, so each is refused with what the library said (hzh22az6h12krctw1nng).
func applyJSONPatch(ops jsonpatch.Patch, d []byte) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("json-patch: the patch does not apply: %v", r)
		}
	}()
	return ops.Apply(d)
}
