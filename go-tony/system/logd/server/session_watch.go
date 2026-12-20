package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"

	tony "github.com/signadot/tony-format/go-tony"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/ir/kpath"
	"github.com/signadot/tony-format/go-tony/libdiff"
	"github.com/signadot/tony-format/go-tony/system/logd/api"
	"github.com/signadot/tony-format/go-tony/system/logd/storage"
	"github.com/signadot/tony-format/go-tony/system/logd/storage/ident"
)

// Watching: establishing a watch, and the goroutine that serves it.
//
// A watch is registered on the request loop and opened and served from its own
// goroutine, which reads the path, refuses a watch on nothing or confirms the watch,
// sends the initial state, replays history when the client asked to resume, and then
// forwards live commits until the session ends or the client falls behind.

// handleWatch handles watch requests.
// watchPath is a watch request's path as the store spells it: validated, and an
// element of a keyed array addressed by its name, whichever sugar the client used
// (ident.CanonicalPath). A watch and its unwatch both ask it, so the path a client
// watched with is the path it unwatches with.
func (s *Session) watchPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if err := validateDataPath(path, roleWatch); err != nil {
		return "", err
	}
	return ident.CanonicalPath(s.storage.SchemaFor(s.scopeID()), path)
}

func (s *Session) handleWatch(id *string, req *api.WatchRequest) {
	path, err := s.watchPath(req.Path)
	if err != nil {
		s.sendError(id, api.ErrCodeInvalidPath, err.Error())
		return
	}

	// Admission: a path is either a single id-less watch or N distinct id-bearing
	// watches, never mixed, so events route unambiguously. Reject an id-less watch
	// when the path is already watched, an id-bearing watch when an id-less watch
	// holds the path, and any request whose id duplicates an existing watch.
	s.watchMu.RLock()
	var reject string
	for _, w := range s.watches {
		if id != nil && w.ID != nil && *w.ID == *id {
			reject = fmt.Sprintf("already watching with id %q", *id)
			break
		}
		if w.Path != path {
			continue
		}
		if id == nil {
			reject = fmt.Sprintf("already watching %q", path)
			break
		}
		if w.ID == nil {
			reject = fmt.Sprintf("%q already has an id-less watch", path)
			break
		}
	}
	s.watchMu.RUnlock()
	if reject != "" {
		s.sendError(id, api.ErrCodeAlreadyWatching, reject)
		return
	}

	// IMPORTANT: Register with hub FIRST to avoid race condition.
	// Events that arrive between Watch and GetCurrentCommit will be queued. With
	// fromCommit, the live loop skips a queued event the replay already covered
	// (commit <= currentCommit). Without it there is no replay to dedup against: the
	// live loop seeds at the first event's commit - 1 instead (watchStream.seedAt).
	// Buffer sized for burst tolerance: Broadcast is non-blocking and fails a watcher whose
	// buffer is full (see WatchHub.Broadcast), so the buffer — not a time grace — is what
	// absorbs a transient read stall before the watch is failed.
	watcher := NewWatcher(path, s.scopeID(), req.FromCommit, 1024)
	watcher.ID = id
	s.hub.Watch(watcher)

	// Now get current commit - this is our replay target
	currentCommit, err := s.storage.GetCurrentCommit()
	if err != nil {
		s.hub.Unwatch(watcher)
		s.sendError(id, api.ErrCodeStorage, fmt.Sprintf("failed to get current commit: %v", err))
		return
	}
	// The path was spelled before the watch was registered, under the schema in force
	// then. A schema commit that changed the keying over it in between is one this watch
	// will never be told about -- it is at or below currentCommit -- and the state it
	// starts from is read under the new keying with the old spelling. Spell it again as
	// the head does, and if that is not what was registered, start over: the request is
	// still in flight, and a moment later it would have been spelled the new way.
	if again, err := s.watchPath(req.Path); err != nil || again != path {
		s.hub.Unwatch(watcher)
		s.handleWatch(id, req)
		return
	}
	// An absolute cursor names a commit the client claims to have seen, and one past the
	// head names a commit that does not exist, as a match refuses it (session_read.go).
	// Accepted, the watch stamped its state with the fictitious commit, and delivered
	// became it: an Ended event handed back a resume point past the head, and docd's
	// high-water mark jumped to it (p478tacqh12krg32msn0 item 11).
	if req.FromCommit != nil && *req.FromCommit > currentCommit {
		s.hub.Unwatch(watcher)
		s.sendError(id, api.ErrCodeCommitNotFound,
			fmt.Sprintf("fromCommit %d is past the head %d", *req.FromCommit, currentCommit))
		return
	}

	// Store watcher
	s.watchMu.Lock()
	s.watches[watchKey(id, path)] = watcher
	s.watchMu.Unlock()

	// A NEGATIVE fromCommit is relative: -N asks for the last N commits, resolved
	// here, against the watermark this watch is being established at. It is clamped
	// rather than refused -- a client asking for a window is asking for what there is,
	// and it cannot name the retained floor by number because it does not know it. An
	// absolute cursor keeps its refusal (forwardEvents), because a client naming a
	// commit is claiming to know where it was.
	//
	// It is clamped to where a watch may start (watchFloor), which is the floor the ping
	// reports, so a router resolving the cursor on a client's behalf lands where this does.
	fromCommit := req.FromCommit
	if fromCommit != nil && *fromCommit < 0 {
		start := currentCommit + *fromCommit
		if floor := s.watchFloor(); start < floor {
			start = floor
		}
		if start < 0 {
			start = 0
		}
		s.log.Debug("relative watch cursor", "path", path, "offset", *fromCommit,
			"watermark", currentCommit, "from", start)
		fromCommit = &start
		watcher.FromCommit = fromCommit
	}

	// The deltas above a cursor being intact is not enough: a watch starts from the STATE
	// at its cursor -- the initial state, or the base a replay steps from -- and beyond
	// compaction's cutoff that state may not be one the store can answer, where a read is
	// answered at the commit that stands for it instead (storage.AnsweredCommit). The
	// watch starts there too: its state is that commit's and says so, and the replay
	// runs from it (er3dnqpkh12krsb2qxn0). A cursor below the floor is not moved; it is
	// refused, as before (forwardEvents).
	//
	// With noInit there is no state event to move the client, which holds the state at
	// its cursor and would be handed deltas that start past it. That is the event loss
	// the floor exists to refuse, and it is refused where the floor's is and as it is
	// (forwardEvents), so a client has one refusal to handle.
	if fromCommit != nil && !req.NoInit && *fromCommit >= s.storage.ReplayFloor() {
		if at := s.storage.AnsweredCommit(*fromCommit); at != *fromCommit {
			s.log.Debug("watch cursor moved to the commit that stands for it", "path", path,
				"fromCommit", *fromCommit, "from", at)
			fromCommit = &at
			watcher.FromCommit = fromCommit
		}
	}

	// Determine replay range
	var replayingTo, replayingFrom *int64
	if fromCommit != nil && *fromCommit < currentCommit {
		replayingTo = &currentCommit
		replayingFrom = fromCommit
	}

	s.readWG.Add(1)
	go s.openWatch(id, watcher, req.WaitIfAbsent, req.NoInit, fromCommit, currentCommit, replayingFrom, replayingTo)
}

// openWatch establishes a watch handleWatch has registered: it reads the path, refuses a
// watch on nothing or confirms it, and serves it. Where the watch sits against the
// requests sent after it was fixed on the loop; what is left is a read, and it runs off
// the loop in a read slot, as a match does. On the loop it was unbounded and one after
// another, and a client opening many watches at once put every read ahead of its own
// heartbeat ping: the ping timed out, and the session went down with every watch on it,
// which the client opened again (x32pp5j0h12krtnvwnn0).
//
// The slot is held through the opening picture, which is the read's memory, and given
// back before the replay and the live stream, which last as long as the watch does.
//
// Every read the watch makes is made under a context that ends with the watch: an
// unwatch, a failure, or the session going. A client that gives up on a watch -- viff's
// reconciler drops a replay at its budget and asks again -- used to leave the replay
// running to its end: its whole-instance seed, every delta in its range, and the sends,
// one more each time the client asked again (k5cvkasah12ks2p445ng). Now the read stops at
// its next record and the replay at its next delta.
func (s *Session) openWatch(id *string, watcher *Watcher, waitIfAbsent, noInit bool,
	fromCommit *int64, currentCommit int64, replayingFrom, replayingTo *int64) {
	if !s.takeReadSlot() {
		s.readWG.Done()
		return
	}
	release := sync.OnceFunc(func() {
		<-s.readSlots
		s.readWG.Done()
	})
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-watcher.Done:
		case <-s.done:
		case <-ctx.Done():
		}
		cancel()
	}()

	// An unwatch is served on the loop and can end the watch while it waits here. The watch
	// request is still owed its one answer, and the answer is that it is not watching.
	gone := func() bool {
		if s.holds(watcher) {
			return false
		}
		s.sendError(id, api.ErrCodeNotWatching,
			fmt.Sprintf("unwatched %q before it was established", watcher.Path))
		return true
	}
	if gone() {
		return
	}

	// One read at the head answers both questions put to it, whether anything is there and
	// what, and a watch that puts neither reads nothing here.
	startCommit := currentCommit
	if fromCommit != nil {
		startCommit = *fromCommit
	}
	head := &pathRead{commit: currentCommit}
	if currentCommit != 0 && (!waitIfAbsent || (!noInit && startCommit == currentCommit)) {
		head.node, head.err = s.readValueAt(ctx, watcher.Path, currentCommit)
	}

	// A watch that will be refused is refused HERE, before the confirmation, so that
	// Watch() means "this watch exists" rather than "the request was well formed".
	//
	// Refusing after the confirmation is refusing too late for a caller who has to decide
	// something on the answer: an HTTP endpoint bridging a watch to a stream has already
	// committed its status by then, and cannot go back and say 404. Waiting a moment for
	// a possible failure does not work either -- with noInit a path that exists and is
	// quiet has no first event, so there is no signal to wait for at any duration.
	//
	// It belongs here on its own terms, too: whether the path holds anything is a fact
	// about the start commit, which is already in hand, and not about the stream.
	//
	// Only asked when the answer could refuse. A client that said waitIfAbsent has told
	// us absence is not a refusal, and pays nothing for the question. One that did not
	// pays a narrow read here, which for a noInit watch is a read it would not otherwise
	// have done.
	// Asked of the HEAD, not of the cursor a replay starts from. "Is anything here?" is a
	// question about the path, and a client resuming from an old cursor is asking it about
	// the path it is resuming -- refusing because the path had not been written yet at
	// commit 0 would 404 every full replay of a path that exists. The seed still reports
	// the cursor's own commit, where absence is history rather than a refusal.
	if !waitIfAbsent {
		if perr := head.absent(watcher.Path); perr != nil {
			if gone() {
				return
			}
			s.hub.Unwatch(watcher)
			s.dropWatch(watcher)
			s.sendError(id, api.ErrCodeNotFound, perr.Error())
			return
		}
	}
	if gone() {
		return
	}

	s.send(api.NewWatchResponseFrom(id, watcher.Path, replayingFrom, replayingTo))
	if noInit {
		head = nil
	}
	s.forwardEvents(ctx, watcher, fromCommit, noInit, currentCommit, head, release)
}

// holds says watcher is still the session's watch under its key. An unwatch removes it.
func (s *Session) holds(watcher *Watcher) bool {
	s.watchMu.RLock()
	defer s.watchMu.RUnlock()
	return s.watches[watchKey(watcher.ID, watcher.Path)] == watcher
}

// dropWatch removes watcher from the session's watches, if it is still there: an unwatch
// may have removed it, and a watch opened since with the same key is another watch.
func (s *Session) dropWatch(watcher *Watcher) {
	key := watchKey(watcher.ID, watcher.Path)
	s.watchMu.Lock()
	if s.watches[key] == watcher {
		delete(s.watches, key)
	}
	s.watchMu.Unlock()
}

// pathRead is a read of the watched path at commit, taken once by openWatch for the two
// questions asked of the head. Nothing is read at commit 0, where nothing was ever
// written.
type pathRead struct {
	commit int64
	node   *ir.Node
	err    error
}

// watchStream is one watch while it runs: the state it carries, and the jobs it does with
// that state -- send the initial picture, replay what the client missed, then stream what
// happens next, with the scoped/baseline difference running through all three.
//
// It is a type because those jobs were one 350-line function which repeated the same
// bookkeeping in each of them, and the bugs were in the repetitions rather than in the
// work: the resume point was advanced in three of the four places it had to be, so a scoped
// watch dropped after an hour told its client to resume from the commit it started at
// (ntadpaech12krandgsn0). Here each thing is done once -- accountFor, stepBaseline,
// emitScoped, fail -- and each job is a method a reader can hold in mind whole.
type watchStream struct {
	s       *Session
	watcher *Watcher
	path    string
	scoped  bool

	// ctx ends with the watch (openWatch), and every read the watch makes is made under it.
	ctx context.Context

	// A watch whose path has no value yet is the ordinary way to start watching
	// something that does not exist. Say it once, quietly, and say so again when it
	// arrives: the pair is a story an operator can follow, where the same line repeated
	// per event is just an alarm they learn to ignore.
	absent *watchAbsence

	// replayedThrough is the commit the replay covered, and the bound the live loop
	// dedups against: a write can race into [hub-register, GetCurrentCommit] and be
	// queued for delivery after it was already replayed.
	replayedThrough int64

	// delivered is the highest commit this watch has ACCOUNTED FOR -- handed to the
	// client on a terminal event as its resume point. It advances even for a commit that
	// produced no event for this path, because the watch is correct through that commit
	// and resuming above it skips replaying history the client already has. Zero until
	// the watch has caught up to anything, which is what a client that never got started
	// should resume from.
	//
	// It advances in ONE place: accountFor. That is the whole reason this type exists.
	delivered int64

	// prev is the watched path's own value at the last delivered commit, nil where the
	// path holds nothing, and it is all a watch holds: the client's own copy, which is
	// what every delta is a delta of (one_delta_shape.md, one rooting).
	//
	// A BASELINE watcher steps it by the stored delta PROJECTED at the path
	// (api.ProjectDelta): what the entry says at or below the path, re-rooted there,
	// which is also what the client is sent. A projection that says nothing is a commit
	// that did not reach the path, and costs nothing; one that is blocked -- an operator
	// above the path states the whole value there -- is answered by a read at the path,
	// which narrows, and the delta sent is the diff. Either way prev is the change GATE: a
	// write that restates a value is not a change, and is not delivered
	// (eagjggjdh12ksg00bsn0). No whole document is held for a watch, at any width.
	//
	// A SCOPED watcher steps too, in the three cases the footprint can vouch for
	// (step): its own scope's commit, whose delta applies last in the fold anyway; a
	// baseline commit that meets no statement of the scope; and a baseline commit under
	// the scope's claim, which is dropped. What is left -- a baseline delta that meets a
	// statement of the scope, where folding it in would let baseline overwrite what the
	// scope holds (9b2vpggxh12ks0qde5n0) -- re-reads the view at the path and sends the
	// difference, and that read folds the scope's live statements, not its history.
	prev   *ir.Node
	seeded bool

	// unseeded counts the commits a replay has stepped without that value (stepUnseeded).
	unseeded int

	// crossing is the change of keying over the path that a replay's range crosses, which
	// ends the watch where the replay reaches it; nil when there is none.
	crossing *keyingEnd
}

// forwardEvents serves one watch until the session ends, the client falls behind, or the
// watch is failed. Three jobs, in order, and the state between them is the stream's.
//
// head is the read openWatch took of the path at currentCommit, which is the initial state
// when the watch starts there; nil when it took none. release gives back the read slot the
// watch was opened in, which it holds through the initial state; nil when it holds none.
func (s *Session) forwardEvents(ctx context.Context, watcher *Watcher, fromCommit *int64, noInit bool, currentCommit int64,
	head *pathRead, release func()) {
	w := &watchStream{
		s:       s,
		ctx:     ctx,
		watcher: watcher,
		path:    watcher.Path,
		scoped:  watcher.Scope != nil, // the watch's scope, fixed when it was made
		absent:  &watchAbsence{log: s.log, path: watcher.Path},
	}

	// Where the initial picture is taken, and what the replay covers.
	startCommit := currentCommit
	if fromCommit != nil {
		startCommit = *fromCommit
		w.replayedThrough = currentCommit
	}

	// Refuse a cursor below the retained delta window before sending ANYTHING. The replay
	// itself would catch this (storage.Deltas returns ErrReplayCompacted), but only
	// after the initial state has gone out -- and a state read below the floor is itself
	// approximate, since compaction leaves historical reads at snapshot granularity.
	// Handing the client a state it cannot trust and then an error is worse than the error
	// alone.
	//
	// The bound matches the replay's: it reads [startCommit+1, ...], so a cursor AT the
	// floor is fine -- "I have through commit F" needs only the deltas above F, which are
	// intact -- and one below it is not.
	if fromCommit != nil {
		if floor := s.storage.ReplayFloor(); *fromCommit < floor {
			s.log.Warn("watch cursor below retained history", "path", w.path, "fromCommit", *fromCommit, "floor", floor)
			s.failWatch(watcher, api.ErrCodeReplayCompacted, fmt.Sprintf(
				"cannot replay from commit %d: delta history is retained only from commit %d; re-watch without fromCommit to re-initialize",
				*fromCommit, floor+1), 0)
			return
		}
		// And a cursor whose deltas are intact and whose state is not, from a client
		// that takes no state: a watch with one was moved to the commit that stands
		// for the cursor (handleWatch), and this one cannot be told it was.
		if at := s.storage.AnsweredCommit(*fromCommit); noInit && at != *fromCommit {
			s.log.Warn("watch cursor's state is no longer held exactly", "path", w.path, "fromCommit", *fromCommit, "startsAt", at)
			s.failWatch(watcher, api.ErrCodeReplayCompacted, fmt.Sprintf(
				"cannot replay from commit %d: the state there is no longer held exactly, and a watch from it starts at commit %d; re-watch without noInit to take the state there, or without fromCommit to re-initialize",
				*fromCommit, at), 0)
			return
		}
	}

	// A replay whose range crosses a change of keying over the path ends at it, as a live
	// watch does, having said what it can before it (keyingEnd).
	if fromCommit != nil {
		if c, array, how, ok := s.storage.KeyingChangeReaching(w.path, *fromCommit, currentCommit); ok {
			w.crossing = &keyingEnd{commit: c, array: array, how: how}
			// The path is spelled as the head spells it. If it did not name the same place
			// before the change, there is nothing true to say about it from there: not
			// its state, which reads as absent, nor its deltas, which do not reach it.
			spelled, err := ident.CanonicalPath(s.storage.SchemaForAt(s.scopeID(), *fromCommit), w.path)
			if err != nil || spelled != w.path {
				w.endKeyingChanged(*w.crossing)
				return
			}
		}
	}

	if !noInit {
		if !w.sendInitialState(startCommit, head) {
			return
		}
		// The state holds every commit through startCommit. A notification queued at
		// or below it -- a write that raced into [hub-register, GetCurrentCommit] --
		// is not a step for the client to take again, and the delta was stepped and
		// sent anyway (0f0f7jswh12ksyxxmdn0). A replay has set this higher already; a
		// noInit watch has sent no state and keeps its lazy seeding (seedAt).
		if w.replayedThrough < startCommit {
			w.replayedThrough = startCommit
		}
	}
	if release != nil {
		release()
	}
	if fromCommit != nil && !w.replay(startCommit, currentCommit) {
		return
	}
	w.live()
}

// keyingEnd is a schema commit that changed the keying of an array overlapping the watched
// path, and so ends the watch (api.ErrCodeKeyingChanged).
type keyingEnd struct {
	commit int64
	array  string
	how    string
}

// endKeyingChanged ends the watch at the schema commit that changed the keying over its
// path. The resume point is that commit, not the last one delivered: the state there is the
// first under the new keying, and a watch resumed from before it would cross it again.
func (w *watchStream) endKeyingChanged(k keyingEnd) {
	w.s.failWatch(w.watcher, api.ErrCodeKeyingChanged, fmt.Sprintf(
		"the keying of %q changed at commit %d (%s): watch again from commit %d, with the state, spelling the path as the schema now does",
		k.array, k.commit, k.how, k.commit), k.commit)
}

// accountFor records that the watch is correct through this commit. Every path through the
// stream ends here, including the ones that deliver nothing: a commit which changed nothing
// under this path, or which the pre-filter proved cannot reach it, still leaves the watch
// correct through it and is a valid resume point.
func (w *watchStream) accountFor(commit int64) {
	if commit > w.delivered {
		w.delivered = commit
	}
}

// over says the watch has ended -- unwatched, failed, or its session gone -- so a read it
// was making was stopped on purpose, and there is no one to tell about it.
func (w *watchStream) over() bool { return w.ctx.Err() != nil }

// fail ends the watch, handing the client the resume point it has earned. A watch that is
// over already is not failed again: its client was answered when it ended, and the key it
// was held under may hold another watch by now.
func (w *watchStream) fail(code, format string, args ...any) {
	if w.over() {
		return
	}
	w.s.failWatch(w.watcher, code, fmt.Sprintf(format, args...), w.delivered)
}

// sendInitialState sends the state at the path as of commit, which is what every delta
// after it applies to. It answers false when the watch has been failed.
//
// head is a read of the path taken already, used when it is at commit; nil is none.
func (w *watchStream) sendInitialState(commit int64, head *pathRead) bool {
	var state *ir.Node // an empty store holds nothing, at any path
	if commit != 0 {
		var err error
		if head != nil && head.commit == commit {
			state, err = head.node, head.err
		} else {
			state, err = w.s.readValueAt(w.ctx, w.path, commit)
		}
		if err != nil {
			if w.over() {
				return false
			}
			// A PathError says which of three things is true about the path, and they
			// want three different volumes -- see PathErrorKind. Anything else is the
			// read failing, which fails the watch.
			var pe *PathError
			switch {
			case errors.As(err, &pe) && pe.Kind == PathBadSegment:
				// This one never resolves, so serving null forever would tell the
				// client its path is empty when it is invalid.
				w.s.log.Warn("watch path cannot be extracted", "path", w.path, "error", err)
				w.fail(api.ErrCodeInvalidPath, "%s", err.Error())
				return false
			case errors.As(err, &pe) && pe.Kind == PathTypeConflict:
				w.s.log.Warn("watched path is shadowed by a non-object", "path", w.path, "error", err)
			case errors.As(err, &pe):
				w.s.log.Debug("watched path has no value yet", "path", w.path, "detail", err.Error())
			default:
				w.s.log.Error("failed to read state for init", "path", w.path, "commit", commit, "error", err)
				w.fail(api.ErrCodeReplayFailed, "failed to read state at commit %d: %v", commit, err)
				return false
			}
			// The wire says absent (WatchEvent.Absent), and the log keeps the story
			// beside it (watchAbsence).
			state = nil
			w.absent.arm()
		}
	}
	w.s.send(api.NewStateEvent(w.watcher.ID, commit, w.path, state))
	w.accountFor(commit)
	return true
}

// seedAt establishes the value deltas are taken against, at commit: one read at the
// watched path, in the session's view, nil where it holds nothing. It answers false when
// the watch has been failed.
//
// A replay seeds at the commit it starts from. A live watch seeds LAZILY, at
// (firstEvent.commit - 1) rather than at the commit it started at, because a write can race
// into [hub-register, GetCurrentCommit] and be queued with a commit at or below it; seeding
// at the start would fold that write into the base and drop its delta. Lazy seeding makes
// every queued or live event a correct forward step.
func (w *watchStream) seedAt(commit int64) bool {
	prev, err := w.s.scopedDocAt(w.ctx, w.path, commit)
	if err != nil {
		if w.over() {
			return false
		}
		w.s.log.Error("failed to read watch base", "path", w.path, "commit", commit, "error", err)
		w.fail(api.ErrCodeReplayFailed, "failed to read state at commit %d: %v", commit, err)
		return false
	}
	w.prev = prev
	w.seeded = true
	return true
}

// stepBaseline advances a baseline watch by one commit's stored delta and sends what it
// says at the watched path, if that changed anything there. It answers false when the
// watch has been failed.
//
// shared says the delta is the hub's copy, which several watchers hold at once: encoding
// mutates a node's parent linkage (ir.FromMap), so what is sent is this watcher's own copy.
// A replayed delta is read from the log for this watcher alone and needs none.
func (w *watchStream) stepBaseline(commit int64, patch *ir.Node, author string, shared bool) bool {
	at, _, ok := api.ProjectDelta(patch, w.path)
	if ok && at == nil {
		// The entry does not reach the path. Correct through this commit, nothing to say.
		w.accountFor(commit)
		return true
	}
	var next, delta *ir.Node
	if ok {
		delta = at
		if shared {
			delta = at.DeepCopy()
		}
		var err error
		next, err = applyAt(w.prev, delta)
		if err != nil {
			w.s.log.Error("failed to apply delta for watch", "path", w.path, "commit", commit, "error", err)
			w.fail(api.ErrCodeReplayFailed, "failed to apply delta at commit %d: %v", commit, err)
			return false
		}
	} else {
		// An operator above the path states the whole value there, and what that leaves
		// at the path is what a read at the path says.
		var err error
		next, err = w.s.scopedDocAt(w.ctx, w.path, commit)
		if err != nil {
			if w.over() {
				return false
			}
			w.s.log.Error("failed to read state for watch", "path", w.path, "commit", commit, "error", err)
			w.fail(api.ErrCodeReplayFailed, "failed to read state at commit %d: %v", commit, err)
			return false
		}
		// Diffed only when there is a change to state, as emitScopedDeltaFrom does: two
		// absences are the equality's case, and a diff has no side to put them on.
		if !api.SameState(next, w.prev) {
			delta = deltaAt(w.prev, next)
		}
	}
	w.accountFor(commit)
	// api.SameState decides what counts as a change; see it for comments. The value held
	// is next either way: stepping took the last one over (api.StepState), so it may be
	// compared and nothing more.
	same := api.SameState(next, w.prev)
	w.prev = next
	if same {
		return true
	}
	w.absent.observe(w.prev)
	w.s.send(patchEvent(w.watcher.ID, commit, w.path, delta, author, next == nil))
	return true
}

// unseededSteps is how many commits a replay steps without the value at its path before it
// reads it: a step without it is a read where the commit states something, and past some
// number of those the one read of the path is the cheaper. Zero reads it first, always.
var unseededSteps = 64

// stepUnseeded is stepBaseline for a replay that does not hold the value at its path: it
// sends the same delta or none, the same way, and holds nothing after. It answers false
// when the watch has been failed.
//
// Whether a delta changes anything is asked where it states something (statedAt), each
// place read as of the commit before. A value read there stood under objects all the way
// down from the watched path, so the delta changes the value at the watched path when it
// changes that one, and leaves it be when it changes none of them. Nothing read there, the
// delta makes something stand where nothing did when what it states is a plain value.
// Whatever is neither is answered as it always was: the value at the path is read as of
// the commit before, and the watch steps by it from then on.
func (w *watchStream) stepUnseeded(commit int64, patch *ir.Node, _ *string, author string, shared bool) bool {
	at, _, ok := api.ProjectDelta(patch, w.path)
	if ok && at == nil {
		w.accountFor(commit)
		return true
	}
	seeded := func() bool {
		return w.seedAt(commit-1) && w.stepBaseline(commit, patch, author, shared)
	}
	// A session that has taken a scope since the watch was made reads in that view.
	if !ok || w.unseeded >= unseededSteps || w.s.scopeID() != nil {
		return seeded()
	}
	places, ok := w.statedAt(at, commit)
	if !ok {
		return seeded()
	}
	w.unseeded++
	changes, unsure := false, false
	for _, pl := range places {
		before, err := w.s.scopedDocAt(w.ctx, pl.path, commit-1)
		if err != nil {
			if w.over() {
				return false
			}
			return seeded() // which fails the watch if the store cannot be read
		}
		if wide(before, wideNodes) < 0 {
			// A place this wide is no cheaper to read than the path: the next commit
			// that reaches the path reads the path, once.
			w.unseeded = unseededSteps
		}
		if before == nil {
			if !plainValue(pl.stated) {
				unsure = true
				continue
			}
			changes = true
			break
		}
		next, err := applyAt(before, pl.stated)
		if err != nil {
			return seeded() // which says what could not be applied
		}
		if !api.SameState(next, before) {
			changes = true
			break
		}
	}
	if !changes && unsure {
		return seeded()
	}
	w.accountFor(commit)
	if !changes {
		return true
	}
	// A delta that states something below the path leaves an object at the path.
	w.absent.observe(at)
	w.s.send(patchEvent(w.watcher.ID, commit, w.path, at, author, false))
	return true
}

// statedPlace is a path below the watched one that a delta states something at, and what.
type statedPlace struct {
	path   string
	stated *ir.Node
}

// statedPlaces is how many places a delta is asked about before the value at the watched
// path is read instead, and recordFields how many values an object of a delta states
// before it is asked about whole rather than value by value.
const (
	statedPlaces = 8
	recordFields = 4
)

// statedAt is the places below the watched path that a delta rooted there states
// something at, as the store reads an entry (patches.Roots): down through its plain
// objects to what each states, which is a value, an operation, a comment, or emptiness.
// An object that states several values is a record, and is one place. It stops at a tag
// or a comment, which says something about the node it is on, and at a keyed array, whose
// elements are not fields of it to a client. ok is false when the delta states something
// at the watched path itself, or at too many places, or under a name that is a number: a
// read at that name finds an element of a sparse array, which an object with that field
// replaces, so that a value read there did not stand under objects.
func (w *watchStream) statedAt(at *ir.Node, commit int64) (places []statedPlace, ok bool) {
	var walk func(path string, n *ir.Node) bool
	walk = func(path string, n *ir.Node) bool {
		if plainObject(n) && !w.s.storage.KeyedAt(w.s.scopeID(), path, commit-1) && !w.s.storage.KeyedAt(w.s.scopeID(), path, commit) {
			values := 0
			for _, v := range n.Values {
				if !plainObject(v) {
					values++
				}
			}
			if values < recordFields {
				for i, f := range n.Fields {
					if _, err := strconv.ParseInt(f.String, 10, 64); err == nil {
						return false
					}
					if !walk(kpath.ChildField(path, f.String), n.Values[i]) {
						return false
					}
				}
				return true
			}
		}
		if path == w.path || len(places) == statedPlaces {
			return false
		}
		places = append(places, statedPlace{path: path, stated: n})
		return true
	}
	ok = walk(w.path, at)
	return places, ok && len(places) > 0
}

// plainObject says a delta's node is an object with named fields and nothing said about
// it: what it states, it states below.
func plainObject(n *ir.Node) bool {
	if n == nil || n.Type != ir.ObjectType || n.Tag != "" || n.Comment != nil || len(n.Fields) == 0 || len(n.Fields) != len(n.Values) {
		return false
	}
	for i, f := range n.Fields {
		if f.Type != ir.StringType || f.Comment != nil || n.Values[i] == nil {
			return false
		}
	}
	return true
}

// wideNodes is how many nodes a place read for one delta may hold before the replay reads
// the value at its path and steps by it.
const wideNodes = 1024

// wide answers how many of left nodes remain after n's: negative when n holds more.
func wide(n *ir.Node, left int) int {
	if n == nil {
		return left
	}
	left--
	for _, v := range n.Values {
		if left < 0 {
			break
		}
		left = wide(v, left)
	}
	return left
}

// plainValue says a delta is a value and nothing else: no operation anywhere in it, so
// that applied where nothing stands it leaves itself standing there.
func plainValue(n *ir.Node) bool {
	if n == nil {
		return false
	}
	if api.HasOperator(n.Tag) {
		return false
	}
	for _, v := range n.Values {
		if !plainValue(v) {
			return false
		}
	}
	return true
}

// applyAt folds a delta rooted at the path into the value there: a client's own step.
// A base that holds nothing is a null to fold onto, and a delta that deletes the path
// leaves nothing, which is not the null it would fold to (api/state.go). It takes prev
// over (api.StepState): the caller holds the answer instead.
func applyAt(prev, delta *ir.Node) (*ir.Node, error) {
	if n := ir.Uncomment(delta); n != nil && ir.TagHas(n.Tag, libdiff.DeleteTag) {
		return nil, nil
	}
	base := prev
	if base == nil {
		base = ir.Null()
	}
	return api.StepState(base, delta)
}

// deltaAt is the delta from prev to next, both the value at the watched path, rooted
// there. Absence is a side of the diff and is stated as what it is: a value arriving where
// there was none is an insert, a value leaving is a delete, and neither is a null, which is
// a value (api/state.go).
func deltaAt(prev, next *ir.Node) *ir.Node {
	if prev == nil || next == nil {
		return libdiff.MakeDiff(prev, next)
	}
	return tony.DiffWith(prev, next, tony.DiffComments(true))
}

// patchEvent is a delta event at path, by author, saying absent when the path holds
// nothing after it.
func patchEvent(id *string, commit int64, path string, delta *ir.Node, author string, absent bool) *api.SessionResponse {
	ev := api.NewPatchEvent(id, commit, path, delta, author)
	ev.Event.Absent = absent
	return ev
}

// step advances the watch by one commit and sends what changed under the path. It answers
// false when the watch has been failed.
//
// A baseline watch steps by the stored delta. A scoped watch steps by its own scope's
// delta the same way, since that delta applies last in the fold whatever baseline does;
// and by a baseline delta when the footprint says the scope has stated nothing at, above
// or beneath what the delta states under the path (storage.BaselineDeltaInScope). A
// baseline delta under the scope's claim is dropped: the view there is the claim. What
// remains overlaps a statement of the scope, and is answered by a read at the path.
func (w *watchStream) step(commit int64, patch *ir.Node, scopeID *string, author string, shared bool) bool {
	if !w.scoped {
		return w.stepBaseline(commit, patch, author, shared)
	}
	// The watch's own scope, as the hub filters by it, not the session's read live:
	// the two are the same once a session says hello once, and a watch answers for
	// the scope it was opened in either way.
	mine := w.watcher.Scope
	if scopeID != nil && *scopeID == *mine {
		w.s.hub.stats.scopeStep.Add(1)
		return w.stepBaseline(commit, patch, author, shared)
	}
	if at, _, ok := api.ProjectDelta(patch, w.path); ok {
		if at == nil {
			w.accountFor(commit)
			return true
		}
		switch w.s.storage.BaselineDeltaInScope(*mine, w.path, at) {
		case storage.BaselineHidden:
			w.s.hub.stats.scopeDrop.Add(1)
			w.accountFor(commit)
			return true
		case storage.BaselineSteps:
			w.s.hub.stats.scopeStep.Add(1)
			return w.stepBaseline(commit, patch, author, shared)
		}
	}
	w.s.hub.stats.scopeReread.Add(1)
	return w.emitScoped(commit, author)
}

// emitScoped advances a scoped watch by one commit and sends what changed under the path.
// It answers false when the watch has been failed.
//
// The delta is recompute-and-diff against the previously emitted state: a scope's raw
// committed patch is not its delta, because scope writes shadow baseline stickily and
// !key merges are identity-based. So there is nothing to fold, and a live commit is
// served exactly as a replayed one is -- the committed delta is not an input here.
//
// The recompute is a read at the path (scopedDocAt -> readValueAt), which narrows; see
// watchStream for what that costs.
func (w *watchStream) emitScoped(commit int64, author string) bool {
	next, err := w.s.emitScopedDelta(w.ctx, w.watcher.ID, w.path, commit, w.prev, author)
	if err != nil {
		if w.over() {
			return false
		}
		w.s.log.Error("failed to read scoped state for watch", "path", w.path, "commit", commit, "error", err)
		w.fail(api.ErrCodeReplayFailed, "failed to read scoped state at commit %d: %v", commit, err)
		return false
	}
	w.prev = next
	w.absent.observe(w.prev)
	w.accountFor(commit)
	return true
}

// errWatchEnded stops a streaming walk because the watch is already over: the step that
// returned false has failed it and told the client why, or the client unwatched it, and
// there is nothing left for the caller to report.
var errWatchEnded = errors.New("watch ended")

// replay sends the deltas the client missed, from the commit it resumed at up to the one
// the watch was established at, then says the replay is complete. It answers false when the
// watch has been failed.
//
// A baseline replay does not read the value at the path to start from. That value is what
// a delta is checked against, and for a client that holds its own state it is read for
// nothing else; at a wide path it is the store, read whole to replay three commits, and a
// client that follows the store by replaying from its cursor paid for the store at every
// step (viff git-issue e6dqywnah12ks02g4nng). Each delta is checked where it states
// something instead (stepUnseeded), and the value is read when that is no longer the
// cheaper thing, or when the watch goes live and holds it from then on (take).
func (w *watchStream) replay(from, to int64) bool {
	if (w.scoped || from == 0 || unseededSteps == 0) && !w.seedAt(from) {
		return false
	}
	if w.crossing != nil {
		// What is before the change, and then the change's ending: no replayComplete,
		// since the replay did not complete.
		to = w.crossing.commit - 1
	}
	if from < to {
		// Streamed, not collected: the range is emitted as it is read, so a wide
		// catch-up costs one entry rather than the whole history
		// (89my9f0kh12ksqknjhn0). The watcher's bounded buffer is where a consumer
		// that cannot keep up is failed, which is the existing contract -- the
		// server does not hold the range on its behalf.
		err := w.eachDelta(from+1, to, func(n *storage.CommitNotification) error {
			step := w.step
			if !w.seeded {
				step = w.stepUnseeded
			}
			if !step(n.Commit, n.Patch, n.ScopeID, n.Author, false) {
				return errWatchEnded
			}
			return nil
		})
		switch {
		case errors.Is(err, errWatchEnded) || w.over():
			// Already over, and the client already told why.
			return false
		case errors.Is(err, storage.ErrReplayCompacted):
			// The cursor predates the retained delta window, so the exact history it
			// asked for no longer exists. Say that specifically: a client told
			// replay_compacted re-watches without fromCommit and re-initializes, where
			// replay_failed reads as a transient fault worth retrying with the same
			// doomed cursor.
			w.s.log.Warn("watch replay below retained history", "path", w.path, "fromCommit", from, "error", err)
			w.fail(api.ErrCodeReplayCompacted,
				"cannot replay from commit %d: %v; re-watch without fromCommit to re-initialize", from, err)
			return false
		case err != nil:
			w.s.log.Error("failed to read patches for replay", "path", w.path, "from", from+1, "to", to, "error", err)
			w.fail(api.ErrCodeReplayFailed, "failed to read patches from commit %d to %d: %v", from+1, to, err)
			return false
		}
	}
	if w.crossing != nil {
		w.endKeyingChanged(*w.crossing)
		return false
	}
	w.s.send(api.NewReplayCompleteEvent(w.watcher.ID, w.path))
	return true
}

// live forwards commits as they happen, until the session ends, the client falls behind, or
// something fails.
func (w *watchStream) live() {
	for {
		select {
		case <-w.s.done:
			return
		case <-w.watcher.Done:
			// Unwatched: the hub no longer sends here, and there is nothing to say.
			return
		case <-w.watcher.Failed:
			// Broadcast dropped this watcher because its buffer was full. Report it as
			// what it is: the client fell behind, and it can resume from what this watch
			// accounted for rather than re-reading the whole document.
			w.fail(api.ErrCodeSlowConsumer, "watch on %q dropped: consumer did not keep up", w.path)
			return
		case notification, ok := <-w.watcher.Events:
			if !ok || !w.take(notification) {
				return
			}
		case ask := <-w.watcher.asks:
			if !w.answer(ask) {
				return
			}
		}
	}
}

// take delivers one live notification: it steps the watch by it, or accounts for it when
// it cannot reach the path. It answers false when the watch has been failed.
func (w *watchStream) take(notification *storage.CommitNotification) bool {
	// Already replayed: a write can race into [hub-register, GetCurrentCommit] and be
	// queued after the replay covered it.
	if notification.Commit <= w.replayedThrough {
		return true
	}
	// A schema commit reaches every watcher; one that changed the keying over this path
	// ends the watch, before anything of the commit is delivered.
	if len(notification.Rekeyed) > 0 {
		if c, array, how, ok := w.s.storage.KeyingChangeReaching(w.path, notification.Commit-1, notification.Commit); ok {
			w.endKeyingChanged(keyingEnd{commit: c, array: array, how: how})
			return false
		}
	}
	// The coarse wake fires this watcher for every write under a shared top-level
	// subtree. The projection says cheaply whether the entry reaches this path at all --
	// a plain merge that misses it says nothing about it -- and a scoped watcher, which
	// re-reads per event, is spared the read exactly then. The watch is still correct
	// through the commit.
	if at, _, ok := api.ProjectDelta(notification.Patch, w.path); ok && at == nil {
		w.accountFor(notification.Commit)
		return true
	}
	if !w.seeded && !w.seedAt(notification.Commit-1) {
		return false
	}
	return w.step(notification.Commit, notification.Patch, notification.ScopeID, notification.Author, true)
}

// answer sends the progress event for commit, carrying commit or a later one the watch is
// also current through: the watch is current through commit once it has taken every
// notification at or below it. The commit is handed over only once the
// dispatcher is past it (handleProgress), so each of those is already in Events, and
// taking what is there -- until it is empty, or until one above commit turns up, since
// notifications arrive in commit order -- takes them all. One above is taken after the
// event, so the stream's commits stay in order. The event is sent from this goroutine,
// the one that sends the watch's events, which is what puts it after them on the stream.
//
// A watcher failed for want of room in Events has missed a notification, perhaps one at
// or below commit, so it is not current through anything: it ends, and its ended event
// is the answer. It answers false when the watch has ended.
func (w *watchStream) answer(commit int64) bool {
	var above *storage.CommitNotification
drain:
	for {
		select {
		case n, ok := <-w.watcher.Events:
			if !ok {
				return false
			}
			if n.Commit > commit {
				above = n
				break drain
			}
			if !w.take(n) {
				return false
			}
		default:
			break drain
		}
	}
	select {
	case <-w.watcher.Failed:
		w.fail(api.ErrCodeSlowConsumer, "watch on %q dropped: consumer did not keep up", w.path)
		return false
	case <-w.watcher.Done:
		return false
	default:
	}
	// The event says the most it can, so the stream's commits stay in order: the commit
	// can reach this stream after a later one it has already taken, and having taken it
	// the watch is current through that one too, since a watcher is handed its
	// notifications in commit order.
	w.accountFor(commit)
	w.s.send(api.NewProgressEvent(w.watcher.ID, w.path, w.delivered))
	return above == nil || w.take(above)
}

func (s *Session) emitScopedDelta(ctx context.Context, id *string, path string, commit int64, prev *ir.Node, author string) (*ir.Node, error) {
	newDoc, err := s.scopedDocAt(ctx, path, commit)
	if err != nil {
		return prev, err
	}
	return s.emitScopedDeltaFrom(id, path, commit, prev, newDoc, author)
}

// emitScopedDeltaFrom sends the change between prev and newDoc, both already trimmed to
// the watched path, as written by author.
func (s *Session) emitScopedDeltaFrom(id *string, path string, commit int64, prev, newDoc *ir.Node, author string) (*ir.Node, error) {
	// What counts as a change is api.SameState's to say, here and in stepBaseline. See
	// it for why the answer counts comments.
	if api.SameState(newDoc, prev) {
		return prev, nil
	}
	// The delta carries what the equality counts, or the two disagree in the other
	// direction: a change SameState reports would be diffed away to nothing and the
	// watcher told a commit happened by a patch that changes nothing. Inert on a
	// document with no comments, like the equality above it.
	//
	// Absence is a side of the diff too, and it is stated as what it is: a value arriving
	// where there was none is an insert, a value leaving is a delete. Neither is a null,
	// which is a value (api/state.go). Both absent is the equality's case, above.
	// Rooted at the path, as the state event was and as a baseline delta is: one
	// rooting, and a client applies what arrives to what it holds.
	s.send(patchEvent(id, commit, path, deltaAt(prev, newDoc), author, newDoc == nil))
	return newDoc, nil
}

// handleUnwatch handles unwatch requests.
func (s *Session) handleUnwatch(id *string, req *api.UnwatchRequest) {
	// Spelled as the watch spelled it: a watch opened with element sugar is held under
	// the element's name, and an unwatch naming the sugar found nothing to close, so the
	// watch stayed open for the session's life (p478tacqh12krg32msn0 item 10).
	path, err := s.watchPath(req.Path)
	if err != nil {
		s.sendError(id, api.ErrCodeInvalidPath, err.Error())
		return
	}

	// req.WatchID targets one specific watch; without it, cancel every watch on the
	// path (the legacy id-less behavior, and a bulk unwatch).
	s.watchMu.Lock()
	var removed []*Watcher
	if req.WatchID != nil {
		key := watchKey(req.WatchID, path)
		if w, ok := s.watches[key]; ok {
			removed = append(removed, w)
			delete(s.watches, key)
		}
	} else {
		for k, w := range s.watches {
			if w.Path == path {
				removed = append(removed, w)
				delete(s.watches, k)
			}
		}
	}
	s.watchMu.Unlock()

	if len(removed) == 0 {
		s.sendError(id, api.ErrCodeNotWatching, fmt.Sprintf("not watching %q", path))
		return
	}

	for _, w := range removed {
		s.hub.Unwatch(w)
	}

	s.send(api.NewUnwatchResponse(id, path))
}

// handleProgress asks the watch named watchID to say, on its own stream, when it is
// current through the head as it stands now (api.SessionRequest.Progress). The request is
// acknowledged with that commit here; the answer is the watch's progress event.
//
// The head is read on the loop, so a write the client sent ahead of the request is at or
// below it, and the acknowledgement is queued before anything the watch sends for the
// request. What the event waits for happens off the loop: the dispatcher reaching the
// head, which puts every notification at or below it in the watcher's Events, and then
// the stream taking the commit, which it does between notifications and not while it is
// still sending the initial state or a replay. A watch that ends first says so with its
// ended event, and the request has nothing more to be told.
func (s *Session) handleProgress(id *string, watchID string) {
	var watcher *Watcher
	s.watchMu.RLock()
	for _, w := range s.watches {
		if w.ID != nil && *w.ID == watchID {
			watcher = w
			break
		}
	}
	s.watchMu.RUnlock()
	if watcher == nil {
		s.sendError(id, api.ErrCodeNotWatching, fmt.Sprintf("no watch with id %q", watchID))
		return
	}
	head, err := s.storage.GetCurrentCommit()
	if err != nil {
		s.sendError(id, api.ErrCodeStorage, fmt.Sprintf("failed to get current commit: %v", err))
		return
	}
	s.send(api.NewProgressResponse(id, head))
	go func() {
		s.storage.WaitDispatched(head)
		select {
		case watcher.asks <- head:
		case <-watcher.Done:
		case <-watcher.Failed:
		case <-s.done:
		}
	}()
}

// cleanupWatches removes all watches on session close.
func (s *Session) cleanupWatches() {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()

	for key, watcher := range s.watches {
		s.hub.Unwatch(watcher)
		delete(s.watches, key)
	}
}

// failWatch terminates an established watch and tells the client, so it can re-establish.
//
// It sends a TERMINAL WATCH EVENT (Ended, with reason), not an error response. The
// distinction is the difference between the client finding out and not, and the failure
// it exists for is silent and not hypothetical: measured, a slice taking sustained writes
// lost 550 of 1000 events and never recovered. The path was —
//
//  1. logd fails a watcher whose buffer it cannot drain: Broadcast runs on the tick's
//     dispatcher and will not block on a slow consumer, so a full buffer drops the
//     watcher (see WatchHub.Broadcast, "fail it loudly").
//  2. "Loudly" meant an error response stamped with the watch's id.
//  3. libctl's read pump sends anything with no Event to deliverResponse, which looks the
//     id up in the table of in-flight REQUESTS. A watch id was never in that table — its
//     request completed when the watch opened — so the failure was logged as "dropping
//     response with no matching request" and thrown away.
//
// The client was then waiting on a watch the server had already abandoned, with no error
// and no events, forever. routeEvent handles Ended correctly and always did (it fails the
// Watch with a WatchEndedError and unregisters it); logd was the only sender not using it,
// while docd had been sending terminal events for mount-membership changes all along.
//
// An error response remains right for rejecting a watch REQUEST that is still in flight —
// handleWatch's admission checks — because that id is in the pending table.
//
// commit is the highest commit this watch accounted for, so the client can resume from it
// rather than re-reading everything; 0 when it never got that far. A keying change is the
// exception: its commit is the schema commit (endKeyingChanged).
//
// failWatch ends a watch and says why: a reason code from the ErrCode* vocabulary, and
// the message that carries what the code cannot. The message goes to the CLIENT as well
// as the log -- it used to be logged and dropped, so a client could be told its cursor was
// compacted but not what the store still held (zmq8bdhwh12kstkqjhn0).
func (s *Session) failWatch(watcher *Watcher, reason, message string, commit int64) {
	s.log.Warn("watch ended", "path", watcher.Path, "reason", reason, "detail", message, "commit", commit)
	// Stamp the watch id so the client fails the right watch (several may share a path).
	s.send(api.NewEndedEvent(watcher.ID, watcher.Path, reason, message, commit))
	s.hub.Unwatch(watcher)
	s.watchMu.Lock()
	delete(s.watches, watchKey(watcher.ID, watcher.Path))
	s.watchMu.Unlock()
}

// absent answers the PathError when the read found nothing at kp, and nil when it found
// something -- which includes a null somebody wrote.
//
// It reads the answer sendInitialState reads, because the two must agree: one refuses the
// watch and the other seeds it, and a watch refused for a path the seed would have found
// is worse than either answer alone.
func (r *pathRead) absent(kp string) *PathError {
	if r.commit == 0 {
		// Nothing has ever been written, so nothing is at kp -- any kp.
		return &PathError{Kind: PathAbsent, Path: kp}
	}
	err := r.err
	var pe *PathError
	if errors.As(err, &pe) && pe.Kind == PathAbsent {
		return pe
	}
	// Anything else is not an answer about the path: let the watch establish and let
	// the seed report it, which is where a read failure has always been reported from.
	return nil
}

// eachDelta walks the commits in [from, to] that can reach the watched path, in the
// session's view, handing each to fn -- one entry in hand at a time (storage.Deltas). A
// watch that ends partway stops the walk at the next entry, with errWatchEnded.
func (w *watchStream) eachDelta(from, to int64, fn func(*storage.CommitNotification) error) error {
	cur, err := w.s.storage.Deltas(from, to, w.s.scopeID(), w.path)
	if err != nil {
		return err
	}
	defer cur.Close()
	for {
		if w.over() {
			return errWatchEnded
		}
		n, err := cur.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(n); err != nil {
			return err
		}
	}
}

// watchFloor is the oldest commit a watch may start from as asked: its deltas are
// retained, and so is its state. That is the replay floor, or the commit a read at the
// replay floor is answered at when compaction has taken what the state there is read
// from -- from which on every commit is read exactly, since it is a root snapshot at or
// above every dropped patch.
func (s *Session) watchFloor() int64 {
	return s.storage.AnsweredCommit(s.storage.ReplayFloor())
}
