# logd: a NoInit replay still materializes the watched path's whole value at fromCommit (seedAt) — can it be skipped?

On signadot's staging (go-tony v0.0.256), every `FromCommit` watch replay starts with `seedAt(from)` (`server/session_watch.go:711`). `seedAt` materializes the watched path's whole value at `from`: the root snapshot at or below it, plus every patch since, projected (`storage.Read` → `openRead`). It does this even when the client said `NoInit`.

viff's reconciler watches `viff` itself, the whole instance, with `NoInit`, and reads only each event's patch (`LogdStore.Since` asked with no patterns: "the state is not read"). So each window refill makes docd build the entire instance at an old commit, which the client never sees.

This is the expensive read in the stalls described in k5cvkasah12ks2p445ng (abandoned replay reads aren't cancelled). When docd snapshots just above the commit a lagging reconciler is stuck on, that read's base and patches are in the file being compacted, and it can't finish inside the client's 15s budget.

## The question, before any change

Can a replay emit its deltas without the full seed? This may well be complex, or not realistic:

- `step` → `emitScoped` → `emitScopedDelta` compares `prev` and the new document. For a path watch, a delta is scoped against the prior value, and the prior value is what `seedAt` provides.
- Keyed arrays (`RaiseState`), a keying change crossing the range (`w.crossing`) and the absence tracking (`w.absent`) may all read `prev`.
- For a watch at the root, or one whose deltas are the raw patches nested at the path, the seed may be unnecessary. For a narrower path it may be essential.

## Possible directions

- Find out which parts of the replay actually read `prev` when `NoInit` is set and the watched path is a prefix of every patch. If none do, skip the seed for that case only.
- Or seed lazily: build `prev` only when a step first needs it.
- Or make the seed cheap where it can be: start from the nearest root snapshot in the active file when one covers `from`.

If none of these is clean, the cancellation issue plus viff-side fixes (bounding the window, keeping partial results, backing off) may be enough, and this can be closed.

## Related

- k5cvkasah12ks2p445ng: a dropped watch doesn't cancel its replay's read.
- ym5vx3z2 and yr5vx3z2 (compaction cost).
