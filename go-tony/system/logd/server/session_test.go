package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/signadot/tony-format/go-tony/encode"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/parse"
	"github.com/signadot/tony-format/go-tony/system/logd/api"
	"github.com/signadot/tony-format/go-tony/system/logd/storage"
)

// mockConn is a mock io.ReadWriteCloser for testing sessions.
// It blocks on Read when buffer is empty (like a real connection).
type mockConn struct {
	readBuf  *bytes.Buffer
	writeBuf *bytes.Buffer
	closed   bool
	mu       sync.Mutex
	cond     *sync.Cond
}

func newMockConn() *mockConn {
	c := &mockConn{
		readBuf:  &bytes.Buffer{},
		writeBuf: &bytes.Buffer{},
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *mockConn) Read(p []byte) (n int, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Block until data is available or connection is closed
	for c.readBuf.Len() == 0 && !c.closed {
		c.cond.Wait()
	}

	if c.closed && c.readBuf.Len() == 0 {
		return 0, io.EOF
	}
	return c.readBuf.Read(p)
}

func (c *mockConn) Write(p []byte) (n int, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, io.ErrClosedPipe
	}
	return c.writeBuf.Write(p)
}

func (c *mockConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.cond.Broadcast() // Wake up any blocked readers
	return nil
}

func (c *mockConn) WriteRequest(req string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readBuf.WriteString(req)
	c.readBuf.WriteString("\n\n") // Blank line as document separator
	c.cond.Signal()               // Wake up reader
}

func (c *mockConn) GetResponses() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeBuf.Bytes()
}

func TestSession_Hello(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()
	conn := newMockConn()

	// Write hello request (bracketed format for wire protocol)
	conn.WriteRequest(`{hello: {clientId: "test-client"}}`)

	session := NewSession("test-server", conn, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	// Run session in background
	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	// Wait a bit for processing
	time.Sleep(50 * time.Millisecond)

	// Close to end session
	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	// Check response
	responses := conn.GetResponses()
	if len(responses) == 0 {
		t.Fatal("expected response")
	}

	// Parse response
	var resp api.SessionResponse
	if err := resp.FromTony(bytes.TrimSpace(responses)); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if resp.Result == nil || resp.Result.Hello == nil {
		t.Fatal("expected hello response")
	}
	if resp.Result.Hello.ServerID != "test-server" {
		t.Errorf("expected serverID 'test-server', got %q", resp.Result.Hello.ServerID)
	}
}

func TestSession_Match(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	// Write some data first
	tx, err := store.NewTx(1, nil)
	if err != nil {
		t.Fatalf("failed to create tx: %v", err)
	}

	patchData, _ := parse.Parse([]byte(`{users: {alice: {name: "Alice"}}}`))
	patch := &api.Patch{
		PathData: api.PathData{Path: "", Data: patchData},
	}
	patcher, err := tx.NewPatcher(patch)
	if err != nil {
		t.Fatalf("failed to create patcher: %v", err)
	}
	result := patcher.Commit()
	if !result.Committed {
		t.Fatalf("failed to commit: %v", result.Error)
	}

	hub := NewWatchHub()
	conn := newMockConn()

	// Write match request (bracketed format for wire protocol)
	conn.WriteRequest(`{id: "req-1", match: {path: users}}`)

	session := NewSession("test-server", conn, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	time.Sleep(50 * time.Millisecond)
	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	responses := conn.GetResponses()
	t.Logf("Response: %s", responses)

	var resp api.SessionResponse
	if err := resp.FromTony(bytes.TrimSpace(responses)); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if resp.ID == nil || *resp.ID != "req-1" {
		t.Errorf("expected id 'req-1', got %v", resp.ID)
	}
	if resp.Result == nil || resp.Result.Match == nil {
		t.Fatal("expected match result")
	}
	if resp.Result.Match.Commit != 1 {
		t.Errorf("expected commit 1, got %d", resp.Result.Match.Commit)
	}
}

func TestSession_MatchAtCommit(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	commitPatch := func(doc string) {
		t.Helper()
		tx, err := store.NewTx(1, nil)
		if err != nil {
			t.Fatalf("failed to create tx: %v", err)
		}
		data, perr := parse.Parse([]byte(doc))
		if perr != nil {
			t.Fatalf("failed to parse %q: %v", doc, perr)
		}
		patcher, err := tx.NewPatcher(&api.Patch{PathData: api.PathData{Path: "", Data: data}})
		if err != nil {
			t.Fatalf("failed to create patcher: %v", err)
		}
		if r := patcher.Commit(); !r.Committed {
			t.Fatalf("failed to commit: %v", r.Error)
		}
	}

	// commit 1: only alice. commit 2: bob joins.
	commitPatch(`{users: {alice: {name: "Alice"}}}`)
	commitPatch(`{users: {bob: {name: "Bob"}}}`)

	hub := NewWatchHub()
	conn := newMockConn()

	// A historical read at commit 1 (before bob), a current read, and an
	// out-of-range commit that must be rejected rather than read as current.
	conn.WriteRequest(`{id: "at1", match: {path: users, commit: 1}}`)
	conn.WriteRequest(`{id: "cur", match: {path: users}}`)
	conn.WriteRequest(`{id: "bad", match: {path: users, commit: 99}}`)

	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: hub})
	done := make(chan error)
	go func() { done <- session.Run() }()

	time.Sleep(50 * time.Millisecond)
	conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	byID := map[string]*api.SessionResponse{}
	for _, doc := range splitTonyDocs(conn.GetResponses()) {
		var resp api.SessionResponse
		if err := resp.FromTony(doc); err != nil {
			t.Fatalf("failed to parse response %q: %v", doc, err)
		}
		if resp.ID != nil {
			r := resp
			byID[*resp.ID] = &r
		}
	}

	// Historical read at commit 1: alice present, bob absent, commit echoed as 1.
	at1 := byID["at1"]
	if at1 == nil || at1.Result == nil || at1.Result.Match == nil {
		t.Fatalf("expected match result for at1, got %+v", at1)
	}
	if at1.Result.Match.Commit != 1 {
		t.Errorf("at1: expected commit 1, got %d", at1.Result.Match.Commit)
	}
	if ir.Get(at1.Result.Match.Body, "alice") == nil {
		t.Errorf("at1: expected alice at commit 1, body=%v", at1.Result.Match.Body)
	}
	if ir.Get(at1.Result.Match.Body, "bob") != nil {
		t.Errorf("at1: bob should not exist at commit 1, body=%v", at1.Result.Match.Body)
	}

	// Current read: both present.
	cur := byID["cur"]
	if cur == nil || cur.Result == nil || cur.Result.Match == nil {
		t.Fatalf("expected match result for cur, got %+v", cur)
	}
	if cur.Result.Match.Commit != 2 {
		t.Errorf("cur: expected commit 2, got %d", cur.Result.Match.Commit)
	}
	if ir.Get(cur.Result.Match.Body, "alice") == nil || ir.Get(cur.Result.Match.Body, "bob") == nil {
		t.Errorf("cur: expected alice and bob, body=%v", cur.Result.Match.Body)
	}

	// Out-of-range commit: rejected, not silently read as current.
	bad := byID["bad"]
	if bad == nil || bad.Error == nil {
		t.Fatalf("expected error response for bad, got %+v", bad)
	}
	if bad.Error.Code != api.ErrCodeCommitNotFound {
		t.Errorf("bad: expected %s, got %s (%s)", api.ErrCodeCommitNotFound, bad.Error.Code, bad.Error.Message)
	}

	// Beyond compaction's cutoff a commit may not be answerable exactly: patches between
	// the snapshot a read starts from and the commit asked are gone, and their survivors
	// fold to a state no commit held. The read is answered at the ceiling, the oldest
	// root snapshot at or after the commit, and says so by its commit
	// (cpqj2tf6h12kr5jxqxn0). Snapshots fall at 2 and 4, and patches 3 and 4 are
	// compacted away.
	if err := store.SwitchDLog(); err != nil {
		t.Fatalf("SwitchDLog: %v", err)
	}
	commitPatch(`{users: {carol: {name: "Carol"}}}`)
	commitPatch(`{users: {dave: {name: "Dave"}}}`)
	if err := store.SwitchDLog(); err != nil {
		t.Fatalf("SwitchDLog: %v", err)
	}
	commitPatch(`{users: {erin: {name: "Erin"}}}`)
	cfg := storage.DefaultCompactionConfig()
	cfg.Cutoff = -time.Hour
	if err := store.Compact(cfg); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	four := []string{"alice", "bob", "carol", "dave"}
	got := runRequests(t, store, hub,
		`{id: "at3", match: {path: users, commit: 3}}`,
		`{id: "at4", match: {path: users, commit: 4}}`,
		`{id: "at5", match: {path: users, commit: 5}}`,
		`{id: "set3", match: {path: "users.*", commit: 3}}`,
		`{id: "cursor3", match: {path: users, commit: 3, cursor: "x"}}`,
		`{id: "zed3", match: {path: users.zed, commit: 3}}`,
		`{id: "zed5", match: {path: users.zed, commit: 5}}`,
		`{id: "key3", match: {path: "users(r1)", commit: 3}}`)
	for _, tc := range []struct {
		id     string
		commit int64
		users  []string // nil for a set's closing answer, which carries no body
		code   string   // an error, which says the commit it answers at
	}{
		{id: "at3", commit: 4, users: four},
		{id: "at4", commit: 4, users: four},
		{id: "at5", commit: 5, users: append(four[:4:4], "erin")},
		{id: "set3", commit: 4},
		// A cursor means nothing on a path naming one node, and settles nothing.
		{id: "cursor3", commit: 4, users: four},
		// Nothing there says where: nothing at 4 is not nothing at 3.
		{id: "zed3", commit: 4, code: api.ErrCodeNotFound},
		{id: "zed5", commit: 5, code: api.ErrCodeNotFound},
		// And so does a path the commit's schema refuses.
		{id: "key3", commit: 4, code: api.ErrCodeInvalidPath},
	} {
		r := got[tc.id]
		if tc.code != "" {
			if r == nil || r.Error == nil || r.Error.Code != tc.code {
				t.Errorf("%s: expected %s, got %+v", tc.id, tc.code, r)
			} else if r.Error.Commit == nil || *r.Error.Commit != tc.commit {
				t.Errorf("%s: %s at commit %v, want %d", tc.id, tc.code, r.Error.Commit, tc.commit)
			}
			continue
		}
		if r == nil || r.Result == nil || r.Result.Match == nil {
			t.Errorf("%s: expected a match result, got %+v", tc.id, r)
			continue
		}
		if r.Result.Match.Commit != tc.commit {
			t.Errorf("%s: answered at commit %d, want %d", tc.id, r.Result.Match.Commit, tc.commit)
		}
		if tc.users == nil {
			continue
		}
		body := r.Result.Match.Body
		if n := len(body.Fields); n != len(tc.users) {
			t.Errorf("%s: %d users, want %v: %s", tc.id, n, tc.users, encode.MustString(body))
		}
		for _, u := range tc.users {
			if ir.Get(body, u) == nil {
				t.Errorf("%s: %s missing: %s", tc.id, u, encode.MustString(body))
			}
		}
	}

	// A paged read at such a commit continues by repeating itself with its cursor: the
	// cursor carries the commit answered, and the commit asked is answered there still.
	const page = `{id: "p", match: {path: "users.*", commit: 3, return: path, limit: 3`
	first := mustSet(t, runSet(t, store, page+`}}`), "p")
	if first.marker.Commit != 4 || first.marker.Cursor == "" {
		t.Fatalf("page 1: commit %d, cursor %q, want commit 4 and a cursor", first.marker.Commit, first.marker.Cursor)
	}
	second := runSet(t, store, fmt.Sprintf(page+`, cursor: %q}}`, first.marker.Cursor))["p"]
	if second == nil || second.err != nil || second.marker == nil {
		t.Fatalf("page 2: %+v", second)
	}
	if second.marker.Commit != 4 || len(first.members)+len(second.members) != 4 {
		t.Errorf("page 2 at commit %d, and %d members over both pages, want commit 4 and 4",
			second.marker.Commit, len(first.members)+len(second.members))
	}
}

func TestSession_MatchWithFilter(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	// Write some data with multiple items
	tx, err := store.NewTx(1, nil)
	if err != nil {
		t.Fatalf("failed to create tx: %v", err)
	}

	patchData, _ := parse.Parse([]byte(`{users: [{id: "1", name: "Alice", active: true}, {id: "2", name: "Bob", active: false}, {id: "3", name: "Charlie", active: true}]}`))
	patch := &api.Patch{
		PathData: api.PathData{Path: "", Data: patchData},
	}
	patcher, err := tx.NewPatcher(patch)
	if err != nil {
		t.Fatalf("failed to create patcher: %v", err)
	}
	result := patcher.Commit()
	if !result.Committed {
		t.Fatalf("failed to commit: %v", result.Error)
	}

	hub := NewWatchHub()
	conn := newMockConn()

	// Write match request with filter (only active users)
	conn.WriteRequest(`{id: "req-1", match: {path: users, data: {active: true}}}`)

	session := NewSession("test-server", conn, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	time.Sleep(50 * time.Millisecond)
	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	responses := conn.GetResponses()
	t.Logf("Response: %s", responses)

	var resp api.SessionResponse
	if err := resp.FromTony(bytes.TrimSpace(responses)); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if resp.Result == nil || resp.Result.Match == nil {
		t.Fatal("expected match result")
	}

	// Should have filtered to only active users (Alice and Charlie)
	body := resp.Result.Match.Body
	if body == nil {
		t.Fatal("expected body in match result")
	}
	if body.Type != ir.ArrayType {
		t.Fatalf("expected array, got %v", body.Type)
	}
	if len(body.Values) != 2 {
		t.Errorf("expected 2 active users, got %d", len(body.Values))
	}
}

// TestSession_MultiWatchAdmission checks the per-path admission rule: distinct
// id-bearing watches on one path coexist; an id-less watch is rejected when the
// path is already watched; a duplicate id is rejected.
func TestSession_MultiWatchAdmission(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()
	conn := newMockConn()
	// noInit keeps the only responses per request its confirmation or error, and
	// waitIfAbsent keeps the paths from being refused for holding nothing -- what is
	// under test is which requests are ADMITTED, not what the paths hold.
	conn.WriteRequest(`{id: "a1", watch: {path: users, noInit: true, waitIfAbsent: true}}`) // ok
	conn.WriteRequest(`{id: "a2", watch: {path: users, noInit: true, waitIfAbsent: true}}`) // ok: distinct id, same path
	conn.WriteRequest(`{id: "a1", watch: {path: posts, noInit: true, waitIfAbsent: true}}`) // reject: duplicate id
	conn.WriteRequest(`{watch: {path: users, noInit: true, waitIfAbsent: true}}`)           // reject: id-less on watched path

	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: hub})
	done := make(chan error)
	go func() { done <- session.Run() }()
	time.Sleep(50 * time.Millisecond)
	conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	var confirms, rejects int
	for _, doc := range splitTonyDocs(conn.GetResponses()) {
		var resp api.SessionResponse
		if err := resp.FromTony(doc); err != nil {
			t.Fatalf("parse %q: %v", doc, err)
		}
		switch {
		case resp.Result != nil && resp.Result.Watch != nil:
			confirms++
		case resp.Error != nil && resp.Error.Code == api.ErrCodeAlreadyWatching:
			rejects++
		default:
			t.Errorf("unexpected response: %q", doc)
		}
	}
	if confirms != 2 {
		t.Errorf("expected 2 watch confirmations, got %d", confirms)
	}
	if rejects != 2 {
		t.Errorf("expected 2 already_watching rejections, got %d", rejects)
	}
}

func TestSession_Patch(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()
	conn := newMockConn()

	// Write patch request (bracketed format for wire protocol)
	conn.WriteRequest(`{id: "patch-1", patch: {path: "", data: {users: {bob: {name: "Bob"}}}}}`)

	commitCalled := false
	session := NewSession("test-server", conn, &SessionConfig{
		Storage:  store,
		Hub:      hub,
		OnCommit: func() { commitCalled = true },
	})

	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	time.Sleep(50 * time.Millisecond)
	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	responses := conn.GetResponses()
	t.Logf("Response: %s", responses)

	var resp api.SessionResponse
	if err := resp.FromTony(bytes.TrimSpace(responses)); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if resp.ID == nil || *resp.ID != "patch-1" {
		t.Errorf("expected id 'patch-1', got %v", resp.ID)
	}
	if resp.Result == nil || resp.Result.Patch == nil {
		t.Fatal("expected patch result")
	}
	if resp.Result.Patch.Commit != 1 {
		t.Errorf("expected commit 1, got %d", resp.Result.Patch.Commit)
	}
	if !commitCalled {
		t.Error("expected onCommit to be called")
	}
}

func TestSession_SubscribeUnsubscribe(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()
	conn := newMockConn()

	// Write subscribe request (bracketed format for wire protocol)
	conn.WriteRequest(`{id: "sub-1", watch: {path: users, waitIfAbsent: true}}`)

	session := NewSession("test-server", conn, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	time.Sleep(50 * time.Millisecond)

	// Check hub has watcher
	if hub.WatcherCount() != 1 {
		t.Errorf("expected 1 watcher, got %d", hub.WatcherCount())
	}

	// Send unsubscribe (bracketed format for wire protocol)
	conn.WriteRequest(`{unwatch: {path: users}}`)

	time.Sleep(50 * time.Millisecond)

	// Check hub has no watcher
	if hub.WatcherCount() != 0 {
		t.Errorf("expected 0 watchers, got %d", hub.WatcherCount())
	}

	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	responses := conn.GetResponses()
	t.Logf("Responses: %s", responses)

	// Should have subscribe result and unsubscribe result
	// Split on blank lines (double newline) to get individual documents
	docs := splitTonyDocs(responses)
	var foundSubscribe, foundUnsubscribe bool
	for _, doc := range docs {
		var resp api.SessionResponse
		if err := resp.FromTony(doc); err != nil {
			t.Logf("failed to parse doc: %v", err)
			continue
		}
		if resp.Result != nil {
			if resp.Result.Watch != nil {
				foundSubscribe = true
				if resp.Result.Watch.Watching != "users" {
					t.Errorf("expected subscribed 'users', got %q", resp.Result.Watch.Watching)
				}
			}
			if resp.Result.Unwatch != nil {
				foundUnsubscribe = true
				if resp.Result.Unwatch.Unwatched != "users" {
					t.Errorf("expected unsubscribed 'users', got %q", resp.Result.Unwatch.Unwatched)
				}
			}
		}
	}
	if !foundSubscribe {
		t.Error("expected subscribe result")
	}
	if !foundUnsubscribe {
		t.Error("expected unsubscribe result")
	}
}

// splitTonyDocs splits response bytes into individual Tony documents.
// Wire format: each document is on a single line, separated by newlines.
func splitTonyDocs(data []byte) [][]byte {
	var docs [][]byte
	// Wire format: split on newlines (each response is on one line)
	parts := bytes.Split(data, []byte("\n"))
	for _, part := range parts {
		part = bytes.TrimSpace(part)
		if len(part) > 0 {
			docs = append(docs, part)
		}
	}
	return docs
}

func TestSession_SubscribeReceivesEvents(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()

	// Connect hub to storage notifications
	store.SetCommitNotifier(hub.Broadcast)

	conn := newMockConn()

	// Write subscribe request (bracketed format for wire protocol)
	conn.WriteRequest(`{watch: {path: users, waitIfAbsent: true}}`)

	session := NewSession("test-server", conn, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	time.Sleep(50 * time.Millisecond)

	// Now commit something that matches the subscription
	tx, err := store.NewTx(1, nil)
	if err != nil {
		t.Fatalf("failed to create tx: %v", err)
	}

	patchData, _ := parse.Parse([]byte(`{users: {alice: {name: "Alice"}}}`))
	patch := &api.Patch{
		PathData: api.PathData{Path: "", Data: patchData},
	}
	patcher, err := tx.NewPatcher(patch)
	if err != nil {
		t.Fatalf("failed to create patcher: %v", err)
	}
	result := patcher.Commit()
	if !result.Committed {
		t.Fatalf("failed to commit: %v", result.Error)
	}

	// Wait for event to be forwarded
	time.Sleep(100 * time.Millisecond)

	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	responses := conn.GetResponses()
	t.Logf("Responses: %s", responses)

	// Should have subscribe result and patch event
	docs := splitTonyDocs(responses)
	var foundEvent bool
	for _, doc := range docs {
		var resp api.SessionResponse
		if err := resp.FromTony(doc); err != nil {
			continue
		}
		if resp.Event != nil && resp.Event.Patch != nil {
			foundEvent = true
			if resp.Event.Commit != 1 {
				t.Errorf("expected event commit 1, got %d", resp.Event.Commit)
			}
		}
	}
	if !foundEvent {
		t.Error("expected to receive patch event from subscription")
	}
}

func TestSession_SubscribeWithReplay(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()

	// Connect hub to storage notifications
	store.SetCommitNotifier(hub.Broadcast)

	// Create some initial commits
	for i := 1; i <= 3; i++ {
		tx, err := store.NewTx(1, nil)
		if err != nil {
			t.Fatalf("failed to create tx: %v", err)
		}
		patchData, _ := parse.Parse([]byte(fmt.Sprintf(`{users: {user%d: {name: "User %d"}}}`, i, i)))
		patch := &api.Patch{
			PathData: api.PathData{Path: "", Data: patchData},
		}
		patcher, err := tx.NewPatcher(patch)
		if err != nil {
			t.Fatalf("failed to create patcher: %v", err)
		}
		result := patcher.Commit()
		if !result.Committed {
			t.Fatalf("failed to commit: %v", result.Error)
		}
	}

	conn := newMockConn()

	// Subscribe with fromCommit=0 to replay from beginning, noInit to skip state event
	conn.WriteRequest(`{watch: {path: users, fromCommit: 0, noInit: true}}`)

	session := NewSession("test-server", conn, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	// Wait for replay to complete
	time.Sleep(100 * time.Millisecond)

	// Now add another commit (live event)
	tx, err := store.NewTx(1, nil)
	if err != nil {
		t.Fatalf("failed to create tx: %v", err)
	}
	patchData, _ := parse.Parse([]byte(`{users: {user4: {name: "User 4"}}}`))
	patch := &api.Patch{
		PathData: api.PathData{Path: "", Data: patchData},
	}
	patcher, err := tx.NewPatcher(patch)
	if err != nil {
		t.Fatalf("failed to create patcher: %v", err)
	}
	result := patcher.Commit()
	if !result.Committed {
		t.Fatalf("failed to commit: %v", result.Error)
	}

	// Wait for live event
	time.Sleep(100 * time.Millisecond)

	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	responses := conn.GetResponses()
	t.Logf("Responses: %s", responses)

	// Parse all documents
	docs := splitTonyDocs(responses)

	var (
		replayedCommits     []int64
		foundReplayComplete bool
		liveCommits         []int64
	)

	inReplay := true
	for _, doc := range docs {
		var resp api.SessionResponse
		if err := resp.FromTony(doc); err != nil {
			continue
		}

		// Check for replay complete
		if resp.Event != nil && resp.Event.ReplayComplete {
			foundReplayComplete = true
			inReplay = false
			continue
		}

		// Track patch events
		if resp.Event != nil && resp.Event.Patch != nil {
			if inReplay {
				replayedCommits = append(replayedCommits, resp.Event.Commit)
			} else {
				liveCommits = append(liveCommits, resp.Event.Commit)
			}
		}
	}

	// Should have received 3 replayed patches (commits 1, 2, 3)
	if len(replayedCommits) != 3 {
		t.Errorf("expected 3 replayed commits, got %d: %v", len(replayedCommits), replayedCommits)
	}

	if !foundReplayComplete {
		t.Error("expected replay complete event")
	}

	// Should have received 1 live event (commit 4)
	if len(liveCommits) != 1 {
		t.Errorf("expected 1 live commit, got %d: %v", len(liveCommits), liveCommits)
	}
	if len(liveCommits) > 0 && liveCommits[0] != 4 {
		t.Errorf("expected live commit 4, got %d", liveCommits[0])
	}
}

func TestSession_SubscribeWithFullStateReplay(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()

	// Create initial state
	tx, err := store.NewTx(1, nil)
	if err != nil {
		t.Fatalf("failed to create tx: %v", err)
	}
	patchData, _ := parse.Parse([]byte(`{users: {alice: {name: "Alice"}}}`))
	patch := &api.Patch{
		PathData: api.PathData{Path: "", Data: patchData},
	}
	patcher, err := tx.NewPatcher(patch)
	if err != nil {
		t.Fatalf("failed to create patcher: %v", err)
	}
	result := patcher.Commit()
	if !result.Committed {
		t.Fatalf("failed to commit: %v", result.Error)
	}

	// Add another commit
	tx, err = store.NewTx(1, nil)
	if err != nil {
		t.Fatalf("failed to create tx: %v", err)
	}
	patchData, _ = parse.Parse([]byte(`{users: {bob: {name: "Bob"}}}`))
	patch = &api.Patch{
		PathData: api.PathData{Path: "", Data: patchData},
	}
	patcher, err = tx.NewPatcher(patch)
	if err != nil {
		t.Fatalf("failed to create patcher: %v", err)
	}
	result = patcher.Commit()
	if !result.Committed {
		t.Fatalf("failed to commit: %v", result.Error)
	}

	conn := newMockConn()

	// Subscribe with fromCommit=1
	// Should get state at commit 1, then patch for commit 2
	conn.WriteRequest(`{watch: {path: users, fromCommit: 1}}`)

	session := NewSession("test-server", conn, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	done := make(chan error)
	go func() {
		done <- session.Run()
	}()

	time.Sleep(100 * time.Millisecond)
	conn.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	responses := conn.GetResponses()
	t.Logf("Responses: %s", responses)

	docs := splitTonyDocs(responses)

	var (
		foundState          bool
		stateCommit         int64
		foundReplayComplete bool
		replayedCommits     []int64
	)

	for _, doc := range docs {
		var resp api.SessionResponse
		if err := resp.FromTony(doc); err != nil {
			continue
		}

		if resp.Event != nil {
			if resp.Event.State != nil {
				foundState = true
				stateCommit = resp.Event.Commit
			}
			if resp.Event.Patch != nil {
				replayedCommits = append(replayedCommits, resp.Event.Commit)
			}
			if resp.Event.ReplayComplete {
				foundReplayComplete = true
			}
		}
	}

	if !foundState {
		t.Error("expected state event")
	}
	if stateCommit != 1 {
		t.Errorf("expected state at commit 1, got %d", stateCommit)
	}

	// Should have replayed commit 2
	if len(replayedCommits) != 1 {
		t.Errorf("expected 1 replayed commit, got %d: %v", len(replayedCommits), replayedCommits)
	}
	if len(replayedCommits) > 0 && replayedCommits[0] != 2 {
		t.Errorf("expected replayed commit 2, got %d", replayedCommits[0])
	}

	if !foundReplayComplete {
		t.Error("expected replay complete event")
	}
}

func TestSession_MultiParticipantTransaction(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()

	// Create session for newtx request
	conn1 := newMockConn()
	conn1.WriteRequest(`{newtx: {participants: 2}}`)

	session1 := NewSession("test-server-1", conn1, &SessionConfig{
		Storage: store,
		Hub:     hub,
	})

	done1 := make(chan error)
	go func() {
		done1 <- session1.Run()
	}()

	time.Sleep(50 * time.Millisecond)

	// Get the txId from response
	responses := conn1.GetResponses()
	t.Logf("NewTx response: %s", responses)
	var resp api.SessionResponse
	if err := resp.FromTony(bytes.TrimSpace(responses)); err != nil {
		t.Fatalf("failed to parse newtx response: %v (raw: %s)", err, responses)
	}

	if resp.Result == nil || resp.Result.NewTx == nil {
		t.Fatalf("expected newtx response, got: %+v", resp)
	}
	txID := resp.Result.NewTx.TxID
	t.Logf("Created transaction with ID: %d", txID)

	// Now submit 2 patches concurrently from different sessions
	var wg sync.WaitGroup
	results := make([]int64, 2)
	errors := make([]error, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()

			conn := newMockConn()
			path := fmt.Sprintf("data%d", idx)
			req := fmt.Sprintf(`{id: "p%d", patch: {txId: %d, path: %s, data: {value: %d}}}`, idx, txID, path, idx)
			conn.WriteRequest(req)

			session := NewSession(fmt.Sprintf("patch-session-%d", idx), conn, &SessionConfig{
				Storage: store,
				Hub:     hub,
			})

			done := make(chan error)
			go func() {
				done <- session.Run()
			}()

			// Wait for response (Commit blocks until all participants join)
			time.Sleep(200 * time.Millisecond)
			conn.Close()

			<-done

			responses := conn.GetResponses()
			var resp api.SessionResponse
			if err := resp.FromTony(bytes.TrimSpace(responses)); err != nil {
				errors[idx] = fmt.Errorf("failed to parse response: %v", err)
				return
			}

			if resp.Error != nil {
				errors[idx] = fmt.Errorf("error response: %s: %s", resp.Error.Code, resp.Error.Message)
				return
			}

			if resp.Result == nil || resp.Result.Patch == nil {
				errors[idx] = fmt.Errorf("expected patch response")
				return
			}

			results[idx] = resp.Result.Patch.Commit
		}(i)
	}

	wg.Wait()

	// Clean up first session
	conn1.Close()
	<-done1

	// Check results
	for i, err := range errors {
		if err != nil {
			t.Errorf("participant %d error: %v", i, err)
		}
	}

	// Both participants should get the same commit number
	if results[0] != results[1] {
		t.Errorf("expected same commit for all participants, got %d and %d", results[0], results[1])
	}
	if results[0] == 0 {
		t.Error("expected non-zero commit number")
	}
	t.Logf("Both participants received commit: %d", results[0])
}

// TestSession_ScopedWatch_COW verifies copy-on-write watch semantics: a scoped
// watcher's delta stream reproduces the scoped read. A baseline write to a leaf the
// scope has already written is shadowed (no delta), while a baseline write to an
// un-owned leaf flows through. This is the watch-side of issue eagjggjdh12ksg00bsn0.
func TestSession_ScopedWatch_COW(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()
	store.SetCommitNotifier(hub.Broadcast)

	conn := newMockConn()
	// Scoped session (scope s1) watching path "a", no initial state event.
	conn.WriteRequest(`{hello: {clientId: "c", scope: "s1"}}`)
	conn.WriteRequest(`{watch: {path: "a", noInit: true, waitIfAbsent: true}}`)

	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: hub})
	done := make(chan error)
	go func() { done <- session.Run() }()
	time.Sleep(50 * time.Millisecond)

	commit := func(scopeID *string, src string) {
		t.Helper()
		txn, err := store.NewTx(1, scopeID)
		if err != nil {
			t.Fatalf("NewTx: %v", err)
		}
		data, err := parse.Parse([]byte(src))
		if err != nil {
			t.Fatalf("parse %q: %v", src, err)
		}
		p, err := txn.NewPatcher(&api.Patch{PathData: api.PathData{Path: "", Data: data}})
		if err != nil {
			t.Fatalf("NewPatcher: %v", err)
		}
		if r := p.Commit(); !r.Committed {
			t.Fatalf("commit %q: %v", src, r.Error)
		}
		time.Sleep(40 * time.Millisecond)
	}

	scope := "s1"
	commit(&scope, `{a: {x: 5}}`) // commit 1: scope writes a.x=5      -> delta
	commit(nil, `{a: {x: 99}}`)   // commit 2: baseline a.x=99 (owned)  -> SUPPRESSED
	commit(nil, `{a: {y: 7}}`)    // commit 3: baseline a.y=7 (unowned) -> delta

	time.Sleep(80 * time.Millisecond)
	conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	var patchCommits []int64
	for _, doc := range splitTonyDocs(conn.GetResponses()) {
		var resp api.SessionResponse
		if err := resp.FromTony(doc); err != nil {
			continue
		}
		if resp.Event != nil && resp.Event.Patch != nil {
			patchCommits = append(patchCommits, resp.Event.Commit)
		}
	}

	// Deltas only at commits 1 and 3; commit 2 (baseline write to scope-owned a.x)
	// must be shadowed. Without the fix, the raw baseline delta at commit 2 would be
	// forwarded (commits [1 2 3]) and the scope's a.x would be overwritten to 99.
	if len(patchCommits) != 2 || patchCommits[0] != 1 || patchCommits[1] != 3 {
		t.Fatalf("scoped watch delta commits = %v, want [1 3] (commit 2 shadowed)", patchCommits)
	}

	// End state: the scope still sees its own a.x=5 plus the baseline a.y=7.
	doc := readAll(t, store, 3, &scope)
	wantInt := func(kp string, want int64) {
		t.Helper()
		v, err := extractPathValue(doc, kp)
		if err != nil {
			t.Errorf("extract %q: %v", kp, err)
			return
		}
		if v.Int64 == nil || *v.Int64 != want {
			t.Errorf("scoped %s = %v, want %d", kp, v, want)
		}
	}
	wantInt("a.x", 5)
	wantInt("a.y", 7)
}

// TestSession_ScopedWatch_QueuedRaceEventNotDropped reproduces the scoped-watch
// regression deterministically: a write that races into the [hub-register,
// GetCurrentCommit] window is queued with commit <= startCommit. The recompute-and-diff
// scoped path skipped it (folding it into the baseline snapshot), dropping exactly one
// delta per watch under rapid writes. It must be delivered.
func TestSession_ScopedWatch_QueuedRaceEventNotDropped(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := storage.Open(tmpDir, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	hub := NewWatchHub()
	store.SetCommitNotifier(hub.Broadcast)

	conn := newMockConn()
	session := NewSession("srv", conn, &SessionConfig{Storage: store, Hub: hub})
	scope := "s1"
	session.scope.Store(&scope)
	defer close(session.done)

	commit := func(src string) int64 {
		t.Helper()
		data, err := parse.Parse([]byte(src))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		txn, err := store.NewTx(1, &scope)
		if err != nil {
			t.Fatalf("tx: %v", err)
		}
		p, err := txn.NewPatcher(&api.Patch{PathData: api.PathData{Path: "", Data: data}})
		if err != nil {
			t.Fatalf("patcher: %v", err)
		}
		r := p.Commit()
		if !r.Committed {
			t.Fatalf("commit: %v", r.Error)
		}
		return r.Commit
	}

	commit(`{a: {f1: 1}}`) // commit 1, before the watch exists

	// handleWatch registers the watcher with the hub FIRST...
	watcher := NewWatcher("a", &scope, nil, 100)
	hub.Watch(watcher)

	// ...then a write races in and its notification queues (commit 2)...
	c2 := commit(`{a: {f2: 2}}`)

	// ...and forwardEvents captures currentCommit = c2. NoInit, like a composed sub-watch.
	go session.forwardEvents(context.Background(), watcher, nil, true /*noInit*/, c2, nil, nil)

	var gotC2 bool
	deadline := time.After(500 * time.Millisecond)
loop:
	for {
		select {
		case out := <-session.outgoing:
			resp := out.resp
			if resp.Event != nil && resp.Event.Patch != nil && resp.Event.Commit == c2 {
				gotC2 = true
			}
		case <-deadline:
			break loop
		}
	}
	if !gotC2 {
		t.Fatalf("scoped watch dropped the queued commit-%d delta (f2): regression", c2)
	}
}

// A write at an array index which names no element is the client's mistake, and
// the client is told which path was wrong. It used to come back as a storage_error
// -- after committing a patch that made every read of the store fail
// (7cdvym1fh12ksmd5g5n0).
func TestSession_PatchPastTheEndOfAnArrayIsInvalidPath(t *testing.T) {
	store, err := storage.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	conn := newMockConn()
	conn.WriteRequest(`{id: "seed", patch: {path: "", data: {votes: [{by: scott}, {by: dee}]}}}`)
	conn.WriteRequest(`{id: "past-end", patch: {path: "votes[2]", data: {by: ana}}}`)

	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: NewWatchHub()})
	done := make(chan error)
	go func() { done <- session.Run() }()

	time.Sleep(50 * time.Millisecond)
	conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	var got *api.SessionError
	for _, line := range bytes.Split(bytes.TrimSpace(conn.GetResponses()), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var resp api.SessionResponse
		if err := resp.FromTony(bytes.TrimSpace(line)); err != nil {
			continue
		}
		if resp.ID != nil && *resp.ID == "past-end" {
			got = resp.Error
		}
	}
	if got == nil {
		t.Fatalf("the write past the end was not refused; responses:\n%s", conn.GetResponses())
	}
	if got.Code != api.ErrCodeInvalidPath {
		t.Errorf("got code %q, want %q: %s", got.Code, api.ErrCodeInvalidPath, got.Message)
	}
	if !strings.Contains(got.Message, "votes[2]") {
		t.Errorf("the message does not name the path that was wrong: %s", got.Message)
	}

	// And the store still reads.
	commit, err := store.GetCurrentCommit()
	if err != nil {
		t.Fatalf("GetCurrentCommit: %v", err)
	}
	if c, err := store.Read(commit, nil, ""); err != nil {
		t.Fatalf("the store is unreadable after a refused write: %v", err)
	} else {
		c.Close()
	}
}

// A `..` names the nodes at any depth, which is a question. Every path a session
// takes but a read's has to name a place -- what a patch is rooted at, what its
// precondition reads, what a watch names -- so it is refused where it arrives, rather
// than turned into something obscure further in. A match answers the set it names,
// and has its own tests (TestSetMatch_Descent).
func TestSession_DescendPathIsRefused(t *testing.T) {
	store, err := storage.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	conn := newMockConn()
	conn.WriteRequest(`{id: "seed", patch: {path: "", data: {a: {b: {c: 1}}}}}`)
	conn.WriteRequest(`{id: "descend-patch", patch: {path: "a..c", data: 2}}`)
	conn.WriteRequest(`{id: "descend-precond", patch: {path: "a.b.c", data: 2, match: {path: "a..c", data: 1}}}`)
	conn.WriteRequest(`{id: "descend-watch", watch: {path: "a..c"}}`)

	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: NewWatchHub()})
	done := make(chan error)
	go func() { done <- session.Run() }()
	time.Sleep(50 * time.Millisecond)
	conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	seen := map[string]*api.SessionError{}
	for _, line := range bytes.Split(bytes.TrimSpace(conn.GetResponses()), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var resp api.SessionResponse
		if err := resp.FromTony(bytes.TrimSpace(line)); err != nil {
			continue
		}
		if resp.ID != nil {
			seen[*resp.ID] = resp.Error
		}
	}
	for _, id := range []string{"descend-patch", "descend-precond", "descend-watch"} {
		got := seen[id]
		if got == nil {
			t.Errorf("%s was not refused; responses:\n%s", id, conn.GetResponses())
			continue
		}
		if got.Code != api.ErrCodeInvalidPath {
			t.Errorf("%s: code %q, want %q: %s", id, got.Code, api.ErrCodeInvalidPath, got.Message)
		}
		if !strings.Contains(got.Message, "any depth") {
			t.Errorf("%s: the message does not say why: %s", id, got.Message)
		}
	}

	commit, err := store.GetCurrentCommit()
	if err != nil {
		t.Fatalf("GetCurrentCommit: %v", err)
	}
	if c, err := store.Read(commit, nil, ""); err != nil {
		t.Fatalf("the store is unreadable after a refused path: %v", err)
	} else {
		c.Close()
	}
}

// TestSession_WildcardPathIsRefusedWhereAPathNamesAPlace pins the refusals a wildcard
// gets where a path must name one place: a patch (pvre1n2fh12ksmptn5n0, where `a.*`
// used to commit a field literally named `*` that no read could reach), the
// precondition a patch carries (which used to read absent and answer match_failed),
// and a watch (t55dmsthh12kssetn5n0, which used to be confirmed and then ended by its
// own first event). A match is the one operation that answers a set, and has its own
// tests.
func TestSession_WildcardPathIsRefusedWhereAPathNamesAPlace(t *testing.T) {
	store, err := storage.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}
	defer store.Close()

	conn := newMockConn()
	conn.WriteRequest(`{id: "seed", patch: {path: "", data: {a: {b: 1}, list: [1, 2]}}}`)
	conn.WriteRequest(`{id: "wild-patch", patch: {path: "a.*", data: 2}}`)
	conn.WriteRequest(`{id: "wild-patch-index", patch: {path: "list[*]", data: 2}}`)
	conn.WriteRequest(`{id: "wild-precond", patch: {path: "a.b", data: 2, match: {path: "a.*", data: 1}}}`)
	conn.WriteRequest(`{id: "wild-watch", watch: {path: "a.*"}}`)

	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: NewWatchHub()})
	done := make(chan error)
	go func() { done <- session.Run() }()
	time.Sleep(50 * time.Millisecond)
	conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session did not complete")
	}

	seen := map[string]*api.SessionResponse{}
	for _, line := range bytes.Split(bytes.TrimSpace(conn.GetResponses()), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var resp api.SessionResponse
		if err := resp.FromTony(bytes.TrimSpace(line)); err != nil {
			continue
		}
		if resp.ID != nil {
			seen[*resp.ID] = &resp
		}
	}
	for _, id := range []string{"wild-patch", "wild-patch-index", "wild-precond", "wild-watch"} {
		resp := seen[id]
		if resp == nil || resp.Error == nil {
			t.Errorf("%s was not refused; responses:\n%s", id, conn.GetResponses())
			continue
		}
		if resp.Error.Code != api.ErrCodeInvalidPath {
			t.Errorf("%s: code %q, want %q: %s", id, resp.Error.Code, api.ErrCodeInvalidPath, resp.Error.Message)
		}
		if !strings.Contains(resp.Error.Message, "names a set of values") {
			t.Errorf("%s: the message does not say why: %s", id, resp.Error.Message)
		}
	}

	// The refused write wrote nothing -- in particular no field named `*`.
	commit, err := store.GetCurrentCommit()
	if err != nil {
		t.Fatalf("GetCurrentCommit: %v", err)
	}
	c, err := store.Read(commit, nil, "a")
	if err != nil {
		t.Fatalf("the store is unreadable after a refused path: %v", err)
	}
	node, err := storage.Collect(c, 1<<20)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if got, _ := node.GetPath(`$."*"`); got != nil {
		t.Errorf(`a refused wildcard write left a literal "*" field: %v`, got)
	}
	if got, _ := node.GetPath("$.b"); got == nil || got.Int64 == nil || *got.Int64 != 1 {
		t.Errorf("the value a refused precondition guarded changed: %v", got)
	}
}
