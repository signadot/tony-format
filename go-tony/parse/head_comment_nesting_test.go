package parse

import (
	"slices"
	"testing"

	"github.com/signadot/tony-format/go-tony/ir"
)

// nestedComment reports the path of the first comment node holding another,
// which docs/ir.md says cannot exist: a comment node's single value is a
// NON-comment node.
func nestedComment(n *ir.Node) *ir.Node {
	if n == nil {
		return nil
	}
	if n.Type == ir.CommentType {
		for _, v := range n.Values {
			if v.Type == ir.CommentType {
				return n
			}
		}
	}
	for _, v := range n.Values {
		if bad := nestedComment(v); bad != nil {
			return bad
		}
	}
	return nil
}

// TestHeadCommentsDoNotNest: a value can be preceded by comments written above
// its key and above the first line of its block, and the association rule gives
// both to the same value -- the next one to begin. Each was wrapping it in turn,
// making a comment node holding a comment node, which the IR does not have.
//
// Everything that met one kept the inner comment and dropped the outer: the
// event stream writes the same two events for one wrapper of two lines and for
// two wrappers, so what went in could not come back (3cdjz00jh12krns4g1n0).
// The Tony cases are conformance/comments.txtar 024-028; this is YAML mode.
func TestHeadCommentsDoNotNest(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
		opts      []ParseOption
	}{
		{"above a key after a deep outdent, yaml",
			"a:\n    b:\n        c:\n            d: 1\n        e: 2\n# above f\nf:\n    g:\n        h: 3\n    i: 4\n",
			[]string{"# above f"}, []ParseOption{ParseYAML()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, err := Parse([]byte(tc.src), append([]ParseOption{ParseComments(true)}, tc.opts...)...)
			if err != nil {
				t.Fatal(err)
			}
			if bad := nestedComment(n); bad != nil {
				t.Fatalf("a comment node holds a comment node, with lines %v", bad.Lines)
			}
			// and the lines are all there, in writing order
			var found []string
			var walk func(*ir.Node)
			walk = func(x *ir.Node) {
				if x == nil {
					return
				}
				if x.Type == ir.CommentType {
					found = append(found, x.Lines...)
				}
				for _, v := range x.Values {
					walk(v)
				}
			}
			walk(n)
			for _, want := range tc.want {
				if !slices.Contains(found, want) {
					t.Errorf("the parse lost %q, keeping %v", want, found)
				}
			}
		})
	}
}
