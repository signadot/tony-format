package parse

import (
	"strings"
	"testing"

	"github.com/signadot/tony-format/go-tony/encode"
)

// A '- ' with no value after it is refused in tony, as a ':' with none is, and is a
// null element in YAML mode, as YAML reads it. It was an element of nothing: `-`
// alone read as [], `a: -` as a: [], and in YAML `- a`, `-`, `- c` read as [a, c]
// (p478tacqh12krg32msn0 item 7; docs/tony.md, Implicit Null). A tag is not a value,
// so a '- ' with only a tag after it is refused too; it was dropped, `- !t` reading
// as [] (v5dn9vfbh12krj9xwsn0). A comment on the dash's line is not a value
// either: `- # c` and `- !t # c` read as [] (vhdn9vfbh12krgb4wsn0). The Tony
// refusals are conformance/refuse.txtar 008-022, and the elements on the line below
// or tagged (wddn9vfbh12ksq7nwsn0) are parse.txtar 048-060; this is YAML mode and
// the encoder.
func TestDanglingDash(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"-\n", "[null]"},
		{"a: -\n", "{a: [null]}"},
		{"-\n-\n", "[null, null]"},
		{"- a\n-\n- c\n", "[a, null, c]"},
		{"- a\n- \n", "[a, null]"},
		{"- # c\n", "[null]"},
	} {
		n, err := Parse([]byte(tc.src), ParseYAML())
		if err != nil {
			t.Errorf("yaml %q: %v", tc.src, err)
			continue
		}
		var b strings.Builder
		_ = encode.Encode(n, &b, encode.EncodeWire(true))
		want, _ := Parse([]byte(tc.want))
		var w strings.Builder
		_ = encode.Encode(want, &w, encode.EncodeWire(true))
		if b.String() != w.String() {
			t.Errorf("yaml %q = %s, want %s", tc.src, b.String(), w.String())
		}
	}
	// What the block encoder writes for a tagged flow element reads back.
	for _, src := range []string{"- !not {a: 1}\n", "- !not [1]\n", "- {a: 1}\n"} {
		n, err := Parse([]byte(src))
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		var b strings.Builder
		if err := encode.Encode(n, &b); err != nil {
			t.Fatal(err)
		}
		if _, err := Parse([]byte(b.String())); err != nil {
			t.Errorf("%q encodes as %q, which is refused: %v", src, b.String(), err)
		}
	}
}
