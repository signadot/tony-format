package tony_test

import (
	"testing"

	tony "github.com/signadot/tony-format/go-tony"
	"github.com/signadot/tony-format/go-tony/encode"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/parse"
)

func pc(t *testing.T, src string) *ir.Node {
	t.Helper()
	n, err := parse.Parse([]byte(src), parse.ParseComments(true))
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	return n
}

// TestDiffCommentsLeavesDataDiffsAlone: with the option on, a change with no
// comments in it produces what it always did. What a comment-keeping diff must
// arrive at is conformance/diff-comments.txtar; this pins go-tony's diff itself.
func TestDiffCommentsLeavesDataDiffsAlone(t *testing.T) {
	for _, tc := range []struct{ a, b string }{
		{"a: 1\n", "a: 2\n"},
		{"a: 1\n", "a: 1\nb: 2\n"},
		{"items:\n- a\n- b\n", "items:\n- a\n"},
		// A data change to an array which holds a commented element: the
		// alignment summarizes every element, so this reached the same panic
		// even though no comment changed.
		{"items:\n- # note\n  a\n- b\n", "items:\n- # note\n  a\n"},
		{"items:\n- # note\n  a\n", "items:\n- # note\n  a\n- c\n"},
		// An UNCHANGED comment on the node whose value changed. The wrappers
		// used to come off one side at a time, so the pair met the comment
		// comparison again half-unwrapped and the comment read as new: here that
		// meant a !replace carrying the whole subtree, for a change to one leaf.
		{"a:\n  # note\n  b: 1\n", "a:\n  # note\n  b: 2\n"},
		{"# note\nname: was\n", "# note\nname: now\n"},
		{"a:\n  # note\n  b:\n    c: 1\n", "a:\n  # note\n  b:\n    c: 2\n"},
		{"name: svc # note\nn: 1\n", "name: svc # note\nn: 2\n"},
	} {
		a, b := pc(t, tc.a), pc(t, tc.b)
		plain := tony.Diff(a, b)
		withC := tony.DiffWith(a, b, tony.DiffComments(true))
		if encode.MustString(plain) != encode.MustString(withC) {
			t.Errorf("%q -> %q: the option changed a data-only diff:\n%s\n%s",
				tc.a, tc.b, encode.MustString(plain), encode.MustString(withC))
		}
	}
}
