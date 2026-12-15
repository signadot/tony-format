package server

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/signadot/tony-format/go-tony/system/logd/api"
	"github.com/signadot/tony-format/go-tony/system/logd/storage"
)

func liveStreams() int {
	buf := make([]byte, 1<<22)
	n := runtime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "(*watchStream).live(")
}

// An unwatch ends the stream that served the watch. The hub stopped sending to it,
// but nothing ended the goroutine, which sat on the watcher's Events until the
// session closed: one leaked per unwatch, for the life of the session
// (4jhyq24nh12kszvjmsn0).
func TestUnwatchEndsTheStream(t *testing.T) {
	store, err := storage.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("open: %s", err)
	}
	defer store.Close()
	narrowWrite(t, store, "", "{a: 1}")

	before := liveStreams()
	conn := newMockConn()
	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: NewWatchHub()})
	done := make(chan error)
	go func() { done <- session.Run() }()

	conn.WriteRequest(`{id: "w", watch: {path: "a"}}`)
	waitFor(t, func() bool { return liveStreams() == before+1 }, "the watch's stream to start")
	conn.WriteRequest(`{id: "u", unwatch: {path: "a", watchId: "w"}}`)
	waitFor(t, func() bool { return liveStreams() == before }, "the unwatch to end the stream")

	conn.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("session did not complete")
	}
}

// A watch open waits for a read slot off the request loop, so an unwatch can reach the
// loop and end the watch before it is established. The watch request is still answered,
// once, and the answer is that it is not watching: no confirmation, no stream
// (x32pp5j0h12krtnvwnn0). The loop answers a ping meanwhile.
func TestUnwatchWhileTheOpenWaitsForASlot(t *testing.T) {
	store, err := storage.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("open: %s", err)
	}
	defer store.Close()
	narrowWrite(t, store, "", "{a: 1}")

	before := liveStreams()
	hub := NewWatchHub()
	conn := newMockConn()
	session := NewSession("test-server", conn, &SessionConfig{Storage: store, Hub: hub})
	for range maxConcurrentReads {
		session.readSlots <- struct{}{} // every slot taken, as by reads in flight
	}
	ls := &liveSession{t: t, conn: conn, hub: hub, done: make(chan error, 1)}
	go func() { ls.done <- session.Run() }()
	t.Cleanup(ls.close)

	ls.send(`{id: "w", watch: {path: "a"}}`)
	ls.send(`{id: "p", ping: {}}`)
	ls.send(`{id: "u", unwatch: {path: "a", watchId: "w"}}`)
	got := ls.until("the pong and the unwatch", func(m map[string][]*api.SessionResponse) bool {
		return len(m["p"]) > 0 && len(m["u"]) > 0
	})
	if r := got["u"][0]; r.Error != nil {
		t.Fatalf("unwatch answered %+v, want it done", r)
	}
	if r := got["w"]; len(r) != 0 {
		t.Fatalf("the watch was answered %+v while it waited for a slot", r[0])
	}

	for range maxConcurrentReads {
		<-session.readSlots
	}
	got = ls.until("the watch's answer", func(m map[string][]*api.SessionResponse) bool { return len(m["w"]) > 0 })
	if e := got["w"][0].Error; e == nil || e.Code != api.ErrCodeNotWatching {
		t.Errorf("the watch was answered %+v, want not_watching", got["w"][0])
	}
	time.Sleep(50 * time.Millisecond)
	if r := ls.byID()["w"]; len(r) != 1 {
		t.Errorf("the watch was answered %d times, want once", len(r))
	}
	if n := liveStreams(); n != before {
		t.Errorf("%d streams running, want %d", n, before)
	}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 2s for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// An unwatch ends a replay in progress, and the reads it makes. viff's reconciler drops a
// replay at its budget and asks again; each abandoned one went on seeding the whole
// instance and walking its range to the end, beside a compaction it slowed
// (k5cvkasah12ks2p445ng). The replay here is held mid-range by a full outgoing buffer, so
// the unwatch lands while it runs: it stops at the next delta, says nothing more -- no
// replay-complete, and no ended event, since the client was answered by the unwatch --
// and a read under the watch's context answers that it was cancelled.
//
// The read is asked twice: with writes since the last snapshot, where it stops between
// the writes it projects, and with a snapshot at the head and nothing after it, where it
// stops in the fold before its first event. There a cancelled read answered that the
// path held nothing, about half the time, since Presence had no error to answer with.
func TestUnwatchEndsAReplay(t *testing.T) {
	store, err := storage.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("open: %s", err)
	}
	defer store.Close()
	const n = 50
	for i := range n {
		narrowWrite(t, store, "a.e"+strconv.Itoa(i), "{n: "+strconv.Itoa(i)+"}")
	}
	head, _ := store.GetCurrentCommit()

	hub := NewWatchHub()
	session := NewSession("test", newMockConn(), &SessionConfig{Storage: store, Hub: hub, OutgoingBuffer: 1})
	defer session.Close()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, at := range []string{"writes since the snapshot", "a snapshot at the head"} {
		if at == "a snapshot at the head" {
			if err := store.SwitchDLog(); err != nil {
				t.Fatalf("snapshot: %s", err)
			}
		}
		for range 20 {
			if _, err := session.readValueAt(cancelled, "a", head); !errors.Is(err, context.Canceled) {
				t.Fatalf("with %s, a read under a cancelled context answered %v, want it cancelled", at, err)
			}
		}
	}

	from := int64(1)
	id := "w"
	watcher := NewWatcher("a", nil, &from, 16)
	watcher.ID = &id
	hub.Watch(watcher)
	session.watches[watchKey(watcher.ID, watcher.Path)] = watcher

	ended := make(chan struct{})
	session.readWG.Add(1)
	go func() {
		defer close(ended)
		session.openWatch(watcher.ID, watcher, true, true, &from, head, &from, &head)
	}()
	next := func() *api.SessionResponse {
		select {
		case o := <-session.outgoing:
			return o.resp
		case <-time.After(2 * time.Second):
			t.Fatal("waited 2s for the watch to send")
			return nil
		}
	}
	if r := next(); r.Result == nil || r.Result.Watch == nil {
		t.Fatalf("first response %+v, want the watch confirmed", r)
	}
	if r := next(); r.Event == nil || r.Event.Patch == nil {
		t.Fatalf("second response %+v, want a replayed delta", r)
	}

	// What handleUnwatch does.
	session.dropWatch(watcher)
	hub.Unwatch(watcher)

	patches := 1
	for {
		select {
		case o := <-session.outgoing:
			switch ev := o.resp.Event; {
			case ev == nil:
				t.Errorf("after the unwatch the watch sent %+v", o.resp)
			case ev.Ended:
				t.Errorf("after the unwatch the watch sent an ended event: %+v", ev)
			case ev.ReplayComplete:
				t.Error("the replay ran to its end after the unwatch")
			default:
				patches++
			}
			continue
		case <-ended:
		case <-time.After(2 * time.Second):
			t.Fatal("the replay did not stop after the unwatch")
		}
		break
	}
	if patches >= n-1 {
		t.Errorf("the replay sent all %d of its deltas after the unwatch", patches)
	}
}
