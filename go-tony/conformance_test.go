package tony

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/txtar"

	"github.com/signadot/tony-format/go-tony/encode"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/libdiff"
	"github.com/signadot/tony-format/go-tony/mergeop"
	"github.com/signadot/tony-format/go-tony/parse"
)

// The conformance corpus (../conformance, described in its README) is the
// language-neutral statement of what a reader accepts and refuses, where
// comments go, and what patch, match, trim and diff do. Each
// test below checks go-tony against the corpus's contract, and then against what
// is true of go-tony alone (its normalized encoding, libdiff.Reverse), which the
// corpus records but does not require of other implementations.

const conformanceDir = "../conformance"

type conformanceCase struct {
	name  string
	files map[string]string
}

func (c *conformanceCase) has(f string) bool {
	_, ok := c.files[f]
	return ok
}

func (c *conformanceCase) node(t *testing.T, f string, opts ...parse.ParseOption) *ir.Node {
	t.Helper()
	n, err := parse.Parse([]byte(c.files[f]), opts...)
	if err != nil {
		t.Fatalf("parse %s: %v\n%s", f, err, c.files[f])
	}
	return n
}

func loadConformance(t *testing.T, op string) []*conformanceCase {
	t.Helper()
	path := filepath.Join(conformanceDir, op+".txtar")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// go-tony outside this repository (e.g. the module cache) has no corpus.
			t.Skipf("no corpus at %s", path)
		}
		t.Fatal(err)
	}
	ar := txtar.Parse(data)
	byName := map[string]*conformanceCase{}
	var cases []*conformanceCase
	for _, f := range ar.Files {
		name, file, ok := strings.Cut(f.Name, "/")
		if !ok {
			t.Fatalf("%s: section %q is not <case>/<file>", path, f.Name)
		}
		c := byName[name]
		if c == nil {
			c = &conformanceCase{name: name, files: map[string]string{}}
			byName[name] = c
			cases = append(cases, c)
		}
		c.files[file] = string(f.Data)
	}
	sort.SliceStable(cases, func(i, j int) bool { return cases[i].name < cases[j].name })
	return cases
}

// irEqual is the corpus's notion of equal values: equal IR, as docs/ir.md gives
// it in JSON -- type, tag, fields in order, values and comments -- with
// presentation tags (ir.IsPresentation) left out, since they say how a value
// was written and not what it is.
func irEqual(a, b *ir.Node) (bool, string, string) {
	ja, err := json.Marshal(stripPresentation(a.Clone()))
	if err != nil {
		return false, err.Error(), ""
	}
	jb, err := json.Marshal(stripPresentation(b.Clone()))
	if err != nil {
		return false, "", err.Error()
	}
	return bytes.Equal(ja, jb), string(ja), string(jb)
}

func stripPresentation(n *ir.Node) *ir.Node {
	if n == nil {
		return nil
	}
	n.Tag = ir.StripPresentation(n.Tag)
	for _, f := range n.Fields {
		stripPresentation(f)
	}
	for _, v := range n.Values {
		stripPresentation(v)
	}
	stripPresentation(n.Comment)
	return n
}

func trimmed(s string) string { return strings.TrimSpace(s) }

func TestConformancePatch(t *testing.T) {
	for _, c := range loadConformance(t, "patch") {
		t.Run(c.name, func(t *testing.T) {
			doc, patch := c.node(t, "doc.tony"), c.node(t, "patch.tony")
			got, err := Patch(doc, patch)
			if c.has("error") {
				if err == nil {
					t.Fatalf("want an error, got\n%s", encode.MustString(got))
				}
				checkError(t, err, c.files["error"])
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := c.node(t, "want.tony")
			if ok, g, w := irEqual(got, want); !ok {
				t.Errorf("IR differs\ngot  %s\nwant %s", g, w)
			}
			// go-tony: the result encodes as want.tony is written.
			if g, w := trimmed(encode.MustString(got)), trimmed(c.files["want.tony"]); g != w {
				t.Errorf("encoding differs\ngot\n%s\nwant\n%s", g, w)
			}
		})
	}
}

func TestConformanceMatch(t *testing.T) {
	for _, c := range loadConformance(t, "match") {
		t.Run(c.name, func(t *testing.T) {
			doc, pat := c.node(t, "doc.tony"), c.node(t, "match.tony")
			got, err := Match(doc, pat)
			if c.has("error") {
				if err == nil {
					t.Fatalf("want an error, got %t", got)
				}
				checkError(t, err, c.files["error"])
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := trimmed(c.files["want"]) == "true"; got != want {
				t.Errorf("got %t want %t", got, want)
			}
			// go-tony: asking for an explanation does not change the verdict, and
			// a failed match says why.
			var why Explanation
			explained, err := Match(doc, pat, Explaining(&why))
			if err != nil || explained != got {
				t.Errorf("explained %t/%v, plain %t", explained, err, got)
			}
			if !got && len(why.Failures) == 0 {
				t.Error("no failure said why")
			}
		})
	}
}

func TestConformanceTrim(t *testing.T) {
	for _, c := range loadConformance(t, "trim") {
		t.Run(c.name, func(t *testing.T) {
			doc := c.node(t, "doc.tony")
			got := Trim(c.node(t, "match.tony"), doc)
			want := c.node(t, "want.tony")
			if ok, g, w := irEqual(got, want); !ok {
				t.Errorf("IR differs\ngot  %s\nwant %s", g, w)
			}
			if g, w := encode.MustString(got), encode.MustString(want); g != w {
				t.Errorf("encoding differs\ngot\n%s\nwant\n%s", g, w)
			}
		})
	}
}

func TestConformanceDiff(t *testing.T) {
	for _, c := range loadConformance(t, "diff") {
		t.Run(c.name, func(t *testing.T) {
			a, b := c.node(t, "a.tony"), c.node(t, "b.tony")
			diff := Diff(a, b)

			// The contract: the diff applies to a and gives b, as data.
			if diff != nil {
				got, err := Patch(a.Clone(), diff)
				if err != nil {
					t.Fatalf("Patch(a, Diff(a, b)): %v", err)
				}
				if !mergeop.RawEqual(got, b) {
					t.Errorf("Patch(a, Diff(a, b)) is not b\ngot\n%s\ndiff\n%s",
						encode.MustString(got), encode.MustString(diff))
				}
			}
			if !c.has("diff.tony") {
				if diff != nil {
					t.Errorf("want no diff, got\n%s", encode.MustString(diff))
				}
				return
			}
			// The recorded diff applies too, whoever produced it.
			got, err := Patch(a.Clone(), c.node(t, "diff.tony"))
			if err != nil {
				t.Fatalf("Patch(a, diff.tony): %v", err)
			}
			if !mergeop.RawEqual(got, b) {
				t.Errorf("Patch(a, diff.tony) is not b\ngot\n%s", encode.MustString(got))
			}

			// go-tony: Diff produces diff.tony as written, and reverses twice to itself.
			if diff == nil {
				t.Fatalf("got no diff, want\n%s", c.files["diff.tony"])
			}
			gotS := trimmed(encode.MustString(diff))
			if w := trimmed(c.files["diff.tony"]); gotS != w {
				t.Errorf("diff differs\ngot\n%s\nwant\n%s", gotS, w)
			}
			rev, err := libdiff.Reverse(diff)
			if err != nil {
				t.Fatal(err)
			}
			revrev, err := libdiff.Reverse(rev)
			if err != nil {
				t.Fatal(err)
			}
			if r := trimmed(encode.MustString(revrev)); r != gotS {
				t.Errorf("Reverse(Reverse(diff)) != diff\n%s\n---\n%s", gotS, r)
			}
		})
	}
}

func TestConformanceParse(t *testing.T) {
	for _, c := range loadConformance(t, "parse") {
		t.Run(c.name, func(t *testing.T) {
			got := c.node(t, "in.tony")
			want := &ir.Node{}
			if err := json.Unmarshal([]byte(c.files["ir.json"]), want); err != nil {
				t.Fatalf("ir.json: %v", err)
			}
			if ok, g, w := irEqual(got, want); !ok {
				t.Errorf("IR differs\ngot  %s\nwant %s", g, w)
			}
			// The contract: encoded.tony, and the implementation's own encoding,
			// read back as the same value.
			if ok, g, w := irEqual(c.node(t, "encoded.tony"), got); !ok {
				t.Errorf("encoded.tony reads as another value\ngot  %s\nwant %s", g, w)
			}
			enc := encode.MustString(got)
			back, err := parse.Parse([]byte(enc))
			if err != nil {
				t.Fatalf("own encoding does not parse: %v\n%s", err, enc)
			}
			if ok, g, w := irEqual(back, got); !ok {
				t.Errorf("own encoding reads as another value\ngot  %s\nwant %s", g, w)
			}

			// go-tony: the IR is ir.json with its presentation tags too, and the
			// normalized encoding is encoded.tony.
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(want)
			if !bytes.Equal(gj, wj) {
				t.Errorf("IR with presentation differs\ngot  %s\nwant %s", gj, wj)
			}
			if w := trimmed(c.files["encoded.tony"]); enc != w {
				t.Errorf("encoding differs\ngot\n%s\nwant\n%s", enc, w)
			}
			if again := encode.MustString(back); again != enc {
				t.Errorf("a second pass wrote\n%s\nafter\n%s", again, enc)
			}
		})
	}
}

func TestConformanceRefuse(t *testing.T) {
	for _, c := range loadConformance(t, "refuse") {
		t.Run(c.name, func(t *testing.T) {
			if src, ok := c.files["in.json"]; ok {
				var n ir.Node
				err := json.Unmarshal([]byte(src), &n)
				if err == nil {
					t.Fatalf("accepted %s as IR", src)
				}
				checkError(t, err, c.files["error"])
				return
			}
			for _, opts := range [][]parse.ParseOption{nil, {parse.ParseComments(true)}} {
				n, err := parse.Parse([]byte(c.files["in.tony"]), opts...)
				if err == nil {
					t.Fatalf("accepted %q (comments kept: %v) as\n%s", c.files["in.tony"], opts != nil, encode.MustString(n))
				}
				checkError(t, err, c.files["error"])
			}
		})
	}
}

// checkError holds go-tony to a case's error part: its message says what each
// line of the part says.
func checkError(t *testing.T, err error, part string) {
	t.Helper()
	for _, want := range strings.Split(trimmed(part), "\n") {
		if want != "" && !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
}

func TestConformanceComments(t *testing.T) {
	keep := parse.ParseComments(true)
	write := func(t *testing.T, n *ir.Node) string {
		t.Helper()
		var b bytes.Buffer
		if err := encode.Encode(n, &b, encode.EncodeComments(true)); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for _, c := range loadConformance(t, "comments") {
		t.Run(c.name, func(t *testing.T) {
			got := c.node(t, "in.tony", keep)
			want := &ir.Node{}
			if err := json.Unmarshal([]byte(c.files["ir.json"]), want); err != nil {
				t.Fatalf("ir.json: %v", err)
			}
			if ok, g, w := irEqual(got, want); !ok {
				t.Errorf("IR differs\ngot  %s\nwant %s", g, w)
			}
			// The contract: encoded.tony, and the implementation's own encoding
			// with comments, read back with every comment where it was.
			if ok, g, w := irEqual(c.node(t, "encoded.tony", keep), got); !ok {
				t.Errorf("encoded.tony reads as another document\ngot  %s\nwant %s", g, w)
			}
			enc := write(t, got)
			back, err := parse.Parse([]byte(enc), keep)
			if err != nil {
				t.Fatalf("own encoding does not parse: %v\n%s", err, enc)
			}
			if ok, g, w := irEqual(back, got); !ok {
				t.Errorf("own encoding reads as another document\ngot  %s\nwant %s", g, w)
			}

			// go-tony: the IR is ir.json with its presentation tags too, the
			// encoding is encoded.tony, and writing what it reads back changes
			// nothing.
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(want)
			if !bytes.Equal(gj, wj) {
				t.Errorf("IR with presentation differs\ngot  %s\nwant %s", gj, wj)
			}
			if enc != c.files["encoded.tony"] {
				t.Errorf("encoding differs\ngot\n%q\nwant\n%q", enc, c.files["encoded.tony"])
			}
			if again := write(t, back); again != enc {
				t.Errorf("a second pass wrote\n%q\nafter\n%q", again, enc)
			}
		})
	}
}

// sortFields orders every object's fields by key, so that irEqual compares them
// as a set: what "the same document" means for a diff, which is order-blind.
func sortFields(n *ir.Node) *ir.Node {
	if n == nil {
		return nil
	}
	if n.Type == ir.ObjectType {
		idx := make([]int, len(n.Fields))
		for i := range idx {
			idx[i] = i
		}
		key := func(i int) string { return string(must(json.Marshal(n.Fields[i]))) }
		sort.SliceStable(idx, func(a, b int) bool { return key(idx[a]) < key(idx[b]) })
		fs, vs := make([]*ir.Node, len(idx)), make([]*ir.Node, len(idx))
		for i, j := range idx {
			fs[i], vs[i] = n.Fields[j], n.Values[j]
		}
		n.Fields, n.Values = fs, vs
	}
	for _, v := range n.Values {
		sortFields(v)
	}
	sortFields(n.Comment)
	return n
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// sameDocument: the same data, with every comment where the other has it.
func sameDocument(a, b *ir.Node) (bool, string, string) {
	return irEqual(sortFields(a.Clone()), sortFields(b.Clone()))
}

func hasComment(n *ir.Node) bool {
	found := false
	_ = n.Visit(func(x *ir.Node, _ bool) (bool, error) {
		found = found || x.Type == ir.CommentType || x.Comment != nil
		return true, nil
	})
	return found
}

func writeWithComments(t *testing.T, n *ir.Node) string {
	t.Helper()
	var b bytes.Buffer
	if err := encode.Encode(n, &b, encode.EncodeComments(true)); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestConformancePatchComments(t *testing.T) {
	keep := parse.ParseComments(true)
	for _, c := range loadConformance(t, "patch-comments") {
		t.Run(c.name, func(t *testing.T) {
			kept, err := Patch(c.node(t, "doc.tony", keep), c.node(t, "patch.tony", keep), mergeop.Comments(true))
			_, plainErr := Patch(c.node(t, "doc.tony", keep), c.node(t, "patch.tony", keep))
			if c.has("error") {
				if err == nil || plainErr == nil {
					t.Fatalf("want a refusal with comments kept and without: got %v, %v", err, plainErr)
				}
				checkError(t, err, c.files["error"])
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if ok, g, w := irEqual(kept, c.node(t, "want.tony", keep)); !ok {
				t.Errorf("comments kept: IR differs\ngot  %s\nwant %s", g, w)
			}
			// The contract without the option: no comment survives, neither the
			// patch's nor the document's, and the data is the same.
			dropped, err := Patch(c.node(t, "doc.tony", keep), c.node(t, "patch.tony", keep))
			if err != nil {
				t.Fatal(err)
			}
			if hasComment(dropped) {
				t.Errorf("comments dropped: one survived\n%s", writeWithComments(t, dropped))
			}
			if ok, g, w := irEqual(dropped, c.node(t, "want.tony")); !ok {
				t.Errorf("comments dropped: IR differs\ngot  %s\nwant %s", g, w)
			}
			// go-tony: the kept result is written as want.tony is.
			if c.has("gap") {
				t.Logf("go-tony's encoding is not checked: %s", trimmed(c.files["gap"]))
			} else if g := writeWithComments(t, kept); g != c.files["want.tony"] {
				t.Errorf("encoding differs\ngot\n%q\nwant\n%q", g, c.files["want.tony"])
			}
		})
	}
}

func TestConformanceDiffComments(t *testing.T) {
	keep := parse.ParseComments(true)
	for _, c := range loadConformance(t, "diff-comments") {
		t.Run(c.name, func(t *testing.T) {
			a, b := c.node(t, "a.tony", keep), c.node(t, "b.tony", keep)

			// Asked about comments: a delta, and it arrives at b, comments included.
			d := DiffWith(a.Clone(), b.Clone(), DiffComments(true))
			if d == nil {
				t.Fatal("no delta between documents whose comments differ")
			}
			got, err := Patch(a.Clone(), d.Clone(), mergeop.Comments(true))
			if err != nil {
				t.Fatalf("Patch(a, DiffWith(a, b)): %v", err)
			}
			if ok, g, w := sameDocument(got, b); !ok {
				t.Errorf("Patch(a, DiffWith(a, b)) is not b\ngot  %s\nwant %s", g, w)
			}
			if c.has("diff.tony") {
				got, err := Patch(a.Clone(), c.node(t, "diff.tony", keep), mergeop.Comments(true))
				if err != nil {
					t.Fatalf("Patch(a, diff.tony): %v", err)
				}
				if ok, g, w := sameDocument(got, b); !ok {
					t.Errorf("Patch(a, diff.tony) is not b\ngot  %s\nwant %s", g, w)
				}
				// go-tony: DiffWith writes diff.tony as recorded.
				if g := writeWithComments(t, d); g != c.files["diff.tony"] {
					t.Errorf("diff differs\ngot\n%q\nwant\n%q", g, c.files["diff.tony"])
				}
			}

			// Not asked: blind. The same data diffs to nothing, and other data
			// to a delta that arrives at b's data.
			plain := Diff(a.Clone(), b.Clone())
			if mergeop.RawEqual(a, b) {
				if plain != nil {
					t.Errorf("a comment-only change has a plain diff\n%s", writeWithComments(t, plain))
				}
				return
			}
			if plain == nil {
				t.Fatal("no plain diff between different data")
			}
			pgot, err := Patch(a.Clone(), plain)
			if err != nil {
				t.Fatal(err)
			}
			if !mergeop.RawEqual(pgot, b) {
				t.Errorf("Patch(a, Diff(a, b)) is not b's data\n%s", writeWithComments(t, pgot))
			}
		})
	}
}

func TestConformanceMatchComments(t *testing.T) {
	keep := parse.ParseComments(true)
	for _, c := range loadConformance(t, "match-comments") {
		t.Run(c.name, func(t *testing.T) {
			got, err := Match(c.node(t, "doc.tony", keep), c.node(t, "match.tony", keep))
			if err != nil {
				t.Fatal(err)
			}
			if want := trimmed(c.files["want"]) == "true"; got != want {
				t.Errorf("got %t want %t", got, want)
			}
		})
	}
}
