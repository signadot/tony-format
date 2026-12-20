package patches

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/signadot/tony-format/go-tony/encode"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/stream"
	"github.com/signadot/tony-format/go-tony/system/logd/api"
)

// record is an entity of sixteen fields, as a mirrored record is.
func record(i int) *ir.Node {
	kvs := make([]ir.KeyVal, 0, 16)
	for f := 0; f < 16; f++ {
		kvs = append(kvs, ir.KeyVal{Key: ir.FromString(fmt.Sprintf("field%02d", f)), Val: ir.FromString(fmt.Sprintf("value %d", i))})
	}
	return ir.FromKeyVals(kvs)
}

// under wraps node in the objects named by path.
func under(node *ir.Node, path ...string) *ir.Node {
	for i := len(path) - 1; i >= 0; i-- {
		node = ir.FromKeyVals([]ir.KeyVal{{Key: ir.FromString(path[i]), Val: node}})
	}
	return node
}

// storeOf is a base holding n records under one container, its keys sorted as storage keeps
// them, and the entries of created commits that each write one record the base does not
// hold, landing among the base's.
func storeOf(n, created int) (base *ir.Node, entries []*ir.Node) {
	kvs := make([]ir.KeyVal, 0, n)
	for i := 0; i < n; i++ {
		kvs = append(kvs, ir.KeyVal{Key: ir.FromString(fmt.Sprintf("r%07d0", i)), Val: record(i)})
	}
	base = under(ir.FromKeyVals(kvs), "viff", "github", "pr")
	for i := 0; i < created; i++ {
		at := fmt.Sprintf("r%07d5", (i*7919)%n)
		entries = append(entries, under(record(i), "viff", "github", "pr", at))
	}
	return base, entries
}

type discard struct{ n int }

func (d *discard) WriteEvent(*stream.Event) error { d.n++; return nil }

func applyTo(tb testing.TB, base *ir.Node, entries []*ir.Node, sink stream.EventWriter) {
	tb.Helper()
	events, err := stream.NodeToEvents(base)
	if err != nil {
		tb.Fatal(err)
	}
	if err := NewStreamingProcessor().ApplyPatches(&eventSliceReader{events: events}, entries, sink); err != nil {
		tb.Fatal(err)
	}
}

// A READ COSTS THE BASE AND THE ENTRIES, NOT ONE TIMES THE OTHER. Entries that create what
// the base does not hold are grafted where they sort, and finding which belong at each key
// of the base was a scan of every one of them: a state of megabytes read a few hundred
// creating commits past its snapshot took seconds, and so did the snapshot that would have
// ended it (viff git-issue e6dqywnah12ks02g4nng). This size took minutes; it is given
// seconds.
func TestGraftingCostsTheBasePlusTheEntries(t *testing.T) {
	base, entries := storeOf(8000, 2000)
	began := time.Now()
	sink := &discard{}
	applyTo(t, base, entries, sink)
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("folding %d creating entries onto %d records took %v", len(entries), 8000, took)
	}
	// Every record is there: seventeen key events and a begin and an end each, and the four
	// containers above them.
	if want := (8000+2000)*(1+1+16*2+1) + 3 + 2*4; sink.n != want {
		t.Errorf("the fold wrote %d events, want %d", sink.n, want)
	}
}

func BenchmarkGraftCreated(b *testing.B) {
	for _, size := range []struct{ n, created int }{{1000, 250}, {2000, 500}, {4000, 1000}, {8000, 2000}} {
		base, entries := storeOf(size.n, size.created)
		b.Run(fmt.Sprintf("records=%d/created=%d", size.n, size.created), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				applyTo(b, base, entries, &discard{})
			}
		})
	}
}

// sorted is node with every object's keys in order, as storage keeps them.
func sorted(node *ir.Node) *ir.Node {
	if node == nil || node.Type != ir.ObjectType {
		return node
	}
	kvs := make([]ir.KeyVal, 0, len(node.Fields))
	for i, f := range node.Fields {
		kvs = append(kvs, ir.KeyVal{Key: f, Val: sorted(node.Values[i])})
	}
	sort.SliceStable(kvs, func(i, j int) bool { return kvs[i].Key.String < kvs[j].Key.String })
	return ir.FromKeyVals(kvs)
}

// randomTree is an object of scalars, arrays of scalars and objects, over a small alphabet
// of names so that entries and base meet, miss and shadow each other.
func randomTree(r *rand.Rand, depth int) *ir.Node {
	names := []string{"a", "b", "b.c", "c", "d", "e", "x/y#1", "z"}
	kvs := []ir.KeyVal{}
	seen := map[string]bool{}
	for i, n := 0, 1+r.Intn(4); i < n; i++ {
		name := names[r.Intn(len(names))]
		if seen[name] {
			continue
		}
		seen[name] = true
		var v *ir.Node
		switch k := r.Intn(10); {
		case depth > 0 && k < 6:
			v = randomTree(r, depth-1)
		case k < 7:
			v = ir.FromSlice([]*ir.Node{ir.FromInt(int64(r.Intn(9))), ir.FromString("s")})
		case k < 8:
			v = ir.FromKeyVals(nil)
		default:
			v = ir.FromInt(int64(r.Intn(100)))
		}
		kvs = append(kvs, ir.KeyVal{Key: ir.FromString(name), Val: v})
	}
	return ir.FromKeyVals(kvs)
}

// THE FOLD ONTO A STREAMED BASE IS THE FOLD ONTO THE DOCUMENT. Whatever the entries create,
// replace or shadow, the events written are those of the base stepped by each entry in
// turn, keys in order.
func TestStreamedFoldIsTheSteppedDocument(t *testing.T) {
	for seed := int64(0); seed < 3000; seed++ {
		r := rand.New(rand.NewSource(seed))
		base := sorted(randomTree(r, 3))
		var entries []*ir.Node
		for i, n := 0, r.Intn(6); i < n; i++ {
			entries = append(entries, randomTree(r, 3))
		}

		want := base.Clone()
		for _, e := range entries {
			var err error
			if want, err = api.StepState(want, e.Clone()); err != nil {
				t.Fatalf("seed %d: stepping the document: %v", seed, err)
			}
		}
		want = sorted(want)

		got, err := applyStreamingProcessor(base.Clone(), entries)
		if err != nil {
			t.Fatalf("seed %d: %v\nbase: %s", seed, err, encode.MustString(base))
		}
		if g, w := encode.MustString(got), encode.MustString(want); g != w {
			t.Fatalf("seed %d:\nbase:\n%s\ngot:\n%s\nwant:\n%s", seed, encode.MustString(base), g, w)
		}
	}
}

// WHAT CANNOT BE GRAFTED IS REFUSED WHERE IT WAS FOUND MISSING: at the close of the deepest
// container of the base above it, or at the scalar it would replace, and not later with
// the base already written out.
func TestUngraftableIsRefusedAtItsContainer(t *testing.T) {
	sparse := func(i int64, v *ir.Node) *ir.Node {
		return ir.FromIntKeysMap(map[uint32]*ir.Node{uint32(i): v})
	}
	for _, c := range []struct {
		name        string
		base, entry *ir.Node
		want        string
	}{{
		name:  "an element missing from a sparse array of the base",
		base:  under(sparse(1, ir.FromString("y")), "a", "items"),
		entry: under(sparse(5, ir.FromString("x")), "a", "items"),
		want:  `cannot graft "a.items{5}" into "a.items"`,
	}, {
		name:  "an element beneath a scalar of the base",
		base:  under(ir.FromInt(1), "a"),
		entry: under(sparse(3, ir.FromString("x")), "a"),
		want:  `segment "{3}" is not a plain field`,
	}} {
		_, err := applyStreamingProcessor(c.base, []*ir.Node{c.entry})
		if err == nil || !strings.Contains(err.Error(), c.want) || (strings.Contains(err.Error(), "cannot graft") && !strings.Contains(c.want, "cannot graft")) {
			t.Errorf("%s: the fold answered %v, want an error saying %s", c.name, err, c.want)
		}
	}
}
