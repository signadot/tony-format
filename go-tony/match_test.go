package tony

import (
	"testing"

	"github.com/signadot/tony-format/go-tony/parse"
)

// TestMatchBadPattern covers patterns rejected when they are built, rather
// than reported as a mismatch: the paths !at cannot use, and the expressions
// !regexp cannot compile.
func TestMatchBadPattern(t *testing.T) {
	for _, match := range []string{
		"!at 3",      // no kpath
		"!at(a,b) 3", // two of them
		"!at('unclosed) 3",
		"!regexp '('", // does not compile
		"!regexp 3",   // not a string
		"!regexp(x) 'a'",
	} {
		doc, err := parse.Parse([]byte("a:\n  b: 3"))
		if err != nil {
			t.Fatal(err)
		}
		m, err := parse.Parse([]byte(match))
		if err != nil {
			t.Errorf("could not parse %q: %v", match, err)
			continue
		}
		res, err := Match(doc, m)
		if err == nil {
			t.Errorf("match %q: got %t, want an error", match, res)
			continue
		}
		t.Logf("match %q: %v", match, err)
	}
}
