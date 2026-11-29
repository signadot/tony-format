package parse

import (
	"strings"
	"testing"
)

// A key names one field. A map writing the same key twice was accepted, and every
// consumer then picked its own field: ir.Get the first, ToMap the last, a match
// neither, a patch the first and then the raw second (p478tacqh12krg32msn0 item 3).
// It is refused where it is written, in every format, naming the key. A merge key is
// not a name, and a map may carry several; it takes a string (docs/tony.md, String
// merge keys), and anything else is refused too (hgmxeqa1h12krafc1dng).
func TestKeyIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		opts      []ParseOption
		want      string
	}{
		{"block", "a: 1\na: 2\n", nil, `duplicate key "a"`},
		{"flow", "{a: 1, b: 2, a: 3}", nil, `duplicate key "a"`},
		{"quoted and bare", "{\"a\": 1, a: 2}", nil, `duplicate key "a"`},
		{"int keys", "{1: x, 1: y}", nil, "duplicate key 1"},
		{"nested", "outer: {a: 1, a: 2}", nil, `duplicate key "a"`},
		{"json", `{"a": 1, "a": 2}`, []ParseOption{ParseJSON()}, `duplicate key "a"`},
		{"yaml", "a: 1\na: 2\n", []ParseOption{ParseYAML()}, `duplicate key "a"`},
		{"merge key over a block object", "a: 1\n<<:\n  m: 1\n", nil, "a merge key takes a string, got Object"},
		{"merge key over a flow array", "{<<: [1]}", nil, "a merge key takes a string, got Array"},
		{"merge key over null", "<<: null\n", nil, "a merge key takes a string, got Null"},
		{"merge key under a head comment", "a: 1\n# c\n<<: 1\n", []ParseOption{ParseComments(true)}, "a merge key takes a string, got Number"},
		{"yaml merge key over a mapping", "<<: {m: 1}\n", []ParseOption{ParseYAML()}, "a merge key takes a string, got Object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.src), tc.opts...)
			if err == nil {
				t.Fatalf("%q parsed", tc.src)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%q: error %q does not say %s", tc.src, err, tc.want)
			}
		})
	}

	// Not refused: the same name in two objects, a key and its element index, two
	// merge keys, a merge key over a block string or a commented one.
	for _, src := range []string{
		"a: {x: 1}\nb: {x: 2}\n",
		"a: 1\n<<: x\n<<: y\nb: 2\n",
		"[{a: 1}, {a: 2}]",
		"a:\n  <<: |\n    t\n  b: 1\n",
		"# c\n<<: x # d\n",
	} {
		if _, err := Parse([]byte(src), ParseComments(true)); err != nil {
			t.Errorf("%q refused: %v", src, err)
		}
	}
}
