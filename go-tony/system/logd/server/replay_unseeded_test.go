package server

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/parse"
	"github.com/signadot/tony-format/go-tony/system/logd/api"
	"github.com/signadot/tony-format/go-tony/system/logd/storage"
)

// replayOf is everything a session sends for a replay of path from a commit, by a client
// that holds its own state.
func replayOf(t *testing.T, store *storage.Storage, hub *WatchHub, path string, from int64, noInit bool) string {
	t.Helper()
	conn := newMockConn()
	conn.WriteRequest(fmt.Sprintf(`{watch: {path: %s, fromCommit: %d, noInit: %v, waitIfAbsent: true}}`, path, from, noInit))
	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: hub})
	done := make(chan error)
	go func() { done <- session.Run() }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(string(conn.GetResponses()), "replayComplete") && !strings.Contains(string(conn.GetResponses()), "ended") {
		if time.Now().After(deadline) {
			t.Fatalf("the replay of %s from %d did not complete:\n%s", path, from, conn.GetResponses())
		}
		time.Sleep(time.Millisecond)
	}
	conn.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("session did not complete")
	}
	return string(conn.GetResponses())
}

// writeAs writes body at path as a session does: its objects carry no tag of how they
// were spelled, and its comments are kept. It answers false when the store refuses it.
func writeAs(t *testing.T, store *storage.Storage, path, body string) bool {
	t.Helper()
	tx, err := store.NewTx(1, nil)
	if err != nil {
		t.Fatalf("newtx: %v", err)
	}
	data, err := parse.Parse([]byte(body), parse.ParseComments(true))
	if err != nil {
		t.Fatalf("parse %q: %v", body, err)
	}
	var strip func(n *ir.Node)
	strip = func(n *ir.Node) {
		if n == nil {
			return
		}
		n.Tag = ir.TagRemove(n.Tag, ir.BracketTag)
		for _, v := range n.Values {
			strip(v)
		}
	}
	strip(data)
	p, err := tx.NewPatcher(&api.Patch{PathData: api.PathData{Path: path, Data: data}})
	if err != nil {
		return false
	}
	return p.Commit().Committed
}

// randomValue is a value of the kinds a store takes: scalars, nulls, arrays, sparse arrays,
// deletes, tagged and commented values, and objects of them over a few names, some of them
// numbers.
func randomValue(r *rand.Rand, depth int) string {
	switch r.Intn(19) {
	case 18:
		if r.Intn(4) == 0 {
			return "!sparsearray {}"
		}
		return fmt.Sprintf("!sparsearray {%d: %d}", r.Intn(2), r.Intn(2))
	case 0:
		return "!delete null"
	case 1:
		return "null"
	case 2:
		return "{}"
	case 3:
		return fmt.Sprintf("[%d]", r.Intn(2))
	case 4:
		return "!foo " + fmt.Sprint(r.Intn(2))
	case 5, 6, 7, 8:
		return fmt.Sprint(r.Intn(2))
	}
	if depth <= 0 {
		return fmt.Sprint(r.Intn(2))
	}
	seen := map[string]bool{}
	fields := []string{}
	for i, n := 0, 1+r.Intn(5); i < n; i++ {
		k := []string{"a", "b", "c", `"0"`, `"1"`, "f0", "f1", "f2", "f3"}[r.Intn(9)]
		if seen[k] {
			continue
		}
		seen[k] = true
		fields = append(fields, k+": "+randomValue(r, depth-1))
	}
	if r.Intn(5) == 0 {
		i := r.Intn(len(fields))
		if r.Intn(2) == 0 {
			fields[i] = "\n# k" + fmt.Sprint(r.Intn(2)) + "\n" + fields[i]
		} else {
			fields[i] = fields[i] + " # l" + fmt.Sprint(r.Intn(2)) + "\n"
		}
	}
	tag := ""
	if r.Intn(10) == 0 {
		tag = "!foo "
	}
	return tag + "{" + strings.Join(fields, ", ") + "}"
}

// randomWrite is a write at the shared path or up to three names below it, so that writes
// create, restate, replace and delete what earlier ones left.
func randomWrite(r *rand.Rand) (path, body string) {
	path = "viff"
	for i, n := 0, r.Intn(4); i < n; i++ {
		path += "." + []string{"a", "b", "c", `"0"`}[r.Intn(4)]
	}
	body = randomValue(r, 3)
	switch r.Intn(8) {
	case 0:
		body = "# c" + fmt.Sprint(r.Intn(2)) + "\n" + body
	case 1:
		body += " # t" + fmt.Sprint(r.Intn(2)) + "\n"
	}
	if path == "viff" && strings.HasPrefix(body, "!delete") {
		body = "{a: 1}"
	}
	return path, body
}

// A REPLAY THAT DOES NOT READ THE VALUE AT ITS PATH SENDS WHAT ONE THAT DOES SENDS. From
// every cursor of histories that create, restate, replace and delete, at the path the
// writes share and at places below it, by a client that holds its state and by one that is
// sent it, the two streams are the same bytes.
func TestReplayUnseededSendsWhatSeededSends(t *testing.T) {
	defer func(n int) { unseededSteps = n }(unseededSteps)
	for seed := int64(0); seed < 50; seed++ {
		r := rand.New(rand.NewSource(seed))
		store, err := storage.Open(t.TempDir(), nil)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		hub := NewWatchHub()
		store.SetCommitNotifier(hub.Broadcast)
		writeAt(t, store, nil, "viff", "{a: {a: {f0: 0}}}")
		var wrote []string
		for i := 0; i < 24; i++ {
			if path, body := randomWrite(r); writeAs(t, store, path, body) {
				wrote = append(wrote, fmt.Sprintf("%s <- %q", path, body))
			}
		}
		head, err := store.GetCurrentCommit()
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"viff", "viff.a", "viff.a.b"} {
			for from := int64(1); from < head; from += 1 + int64(r.Intn(4)) {
				noInit := r.Intn(4) != 0
				unseededSteps = 0
				want := replayOf(t, store, hub, path, from, noInit)
				// Some replays read the value partway, which is every replay that outlasts
				// what it is given.
				unseededSteps = []int{64, 64, 3}[r.Intn(3)]
				got := replayOf(t, store, hub, path, from, noInit)
				if got != want {
					t.Fatalf("seed %d: replay of %s from %d, with %d steps unseeded:\n%s\nwant:\n%s\nwrites:\n%s",
						seed, path, from, unseededSteps, got, want, strings.Join(wrote, "\n"))
				}
			}
		}
		store.Close()
	}
}

// The histories a replay that asks about a delta where it states something has to get
// right for a reason of its own: a comment on an object says something about that object,
// and a named field written where a sparse array holds an element of that number replaces
// the array.
func TestReplayUnseededWhereThePlaceIsNotTheWholeOfIt(t *testing.T) {
	defer func(n int) { unseededSteps = n }(unseededSteps)
	for _, writes := range [][][2]string{
		{{"viff", "{a: {b: {f: 1}}}"}, {"viff.a", "{b: {f: 1} # line\n}"}},
		{{"viff", "{a: {b: {c: 1}}}"}, {"viff.a", "{b: {c: 1}}\n# trailing"}},
		{{"viff", "{a: !sparsearray {0: 1}}"}, {"viff", `{a: {"0": 1}}`}},
	} {
		store, err := storage.Open(t.TempDir(), nil)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		hub := NewWatchHub()
		store.SetCommitNotifier(hub.Broadcast)
		for _, w := range writes {
			if !writeAs(t, store, w[0], w[1]) {
				t.Fatalf("%s <- %q was refused", w[0], w[1])
			}
		}
		for _, path := range []string{"viff", "viff.a"} {
			unseededSteps = 0
			want := replayOf(t, store, hub, path, 1, true)
			unseededSteps = 64
			if got := replayOf(t, store, hub, path, 1, true); got != want || !strings.Contains(got, "commit: 2") {
				t.Errorf("after %q, replay of %s from 1:\n%s\nwant, with commit 2 in it:\n%s", writes, path, got, want)
			}
		}
		store.Close()
	}
}

// A SPARSE ARRAY WRITTEN OVER AN OBJECT REPLACES IT, AND WHAT STOOD BELOW IS GONE. A read
// below it and a watch below it projected the write onto their path as one that says
// nothing there, the array having no field of that name, and went on answering what the
// object held. Written where a sparse array already stands it merges, and nothing below it
// by name was there to lose.
func TestBelowAnObjectASparseArrayReplaced(t *testing.T) {
	defer func(n int) { unseededSteps = n }(unseededSteps)
	for _, second := range [][2]string{
		{"viff", "{a: !sparsearray {0: 1}}"},
		{"viff.a", "!sparsearray {0: 1}"},
		{"viff.a", "!sparsearray {}"},
	} {
		store, err := storage.Open(t.TempDir(), nil)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		hub := NewWatchHub()
		store.SetCommitNotifier(hub.Broadcast)
		for _, w := range [][2]string{{"viff", "{a: {b: {f: 1}}}"}, second, {"viff", "{c: 1}"}, {"viff.a.b", "{f: 2}"}} {
			if !writeAs(t, store, w[0], w[1]) {
				t.Fatalf("%s <- %q was refused", w[0], w[1])
			}
		}
		for _, steps := range []int{0, 64} {
			unseededSteps = steps
			got := replayOf(t, store, hub, "viff.a.b", 1, true)
			for _, want := range []string{"{absent: true commit: 2 patch: !delete {f: 1} path: viff.a.b}", "{commit: 4 patch: {f: 2} path: viff.a.b}"} {
				if !strings.Contains(got, want) {
					t.Errorf("after %q, with %d steps unseeded, replay of viff.a.b from 1:\n%s\nwant in it: %s", second, steps, got, want)
				}
			}
			if strings.Contains(got, "commit: 3") {
				t.Errorf("after %q, replay of viff.a.b from 1 has commit 3, which wrote elsewhere:\n%s", second, got)
			}
		}
		// A read there at the commit, which is what a watch sent its state begins with.
		for _, at := range []int64{2, 3} {
			if got := replayOf(t, store, hub, "viff.a.b", at, false); !strings.Contains(got, fmt.Sprintf("{absent: true commit: %d path: viff.a.b}", at)) {
				t.Errorf("after %q, state of viff.a.b at %d:\n%s\nwant absent", second, at, got)
			}
		}
		store.Close()
	}
}

// AN OBJECT WRITTEN OVER A SPARSE ARRAY OR AN ARRAY REPLACES IT, AND ITS ELEMENTS ARE GONE.
// The write names fields and no element, so the index has it at the array's path as one
// that passed through on its way elsewhere, and a watch at an element was never handed the
// commit: it went on holding the element, while a read there said it was gone.
func TestAtAnElementOfWhatAnObjectReplaced(t *testing.T) {
	defer func(n int) { unseededSteps = n }(unseededSteps)
	for _, c := range [][3]string{
		{"{a: !sparsearray {0: {x: 1}}}", "viff.a{0}", "{x: 1}"},
		{"{a: !sparsearray {0: {x: 1}}}", "viff.a{0}.x", "1"},
		{"{a: [{x: 1}]}", "viff.a[0]", "{x: 1}"},
	} {
		first, path, held := c[0], c[1], c[2]
		store, err := storage.Open(t.TempDir(), nil)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		hub := NewWatchHub()
		store.SetCommitNotifier(hub.Broadcast)
		for _, w := range [][2]string{{"viff", first}, {"viff", "{a: {b: 1}}"}, {"viff", "{c: 1}"}} {
			if !writeAs(t, store, w[0], w[1]) {
				t.Fatalf("%s <- %q was refused", w[0], w[1])
			}
		}
		for _, steps := range []int{0, 64} {
			unseededSteps = steps
			got := replayOf(t, store, hub, path, 1, true)
			if want := fmt.Sprintf("{absent: true commit: 2 patch: !delete %s path: %s}", held, path); !strings.Contains(got, want) {
				t.Errorf("over %q, with %d steps unseeded, replay of %s from 1:\n%s\nwant in it: %s", first, steps, path, got, want)
			}
			if strings.Contains(got, "commit: 3") {
				t.Errorf("over %q, replay of %s from 1 has commit 3, which wrote elsewhere:\n%s", first, path, got)
			}
		}
		if got := replayOf(t, store, hub, path, 2, false); !strings.Contains(got, fmt.Sprintf("{absent: true commit: 2 path: %s}", path)) {
			t.Errorf("over %q, state of %s at 2:\n%s\nwant absent", first, path, got)
		}
		store.Close()
	}
}
