# logd: a dropped watch does not cancel its replay's read, which keeps its read slot and runs to the end

On signadot's staging (docd-0 on go-tony v0.0.256, viff 2279a176), viff's reconciler stalled 25–40 minutes, seven times between Dec 14 21:20 and Dec 15 18:42. Each stall lasted exactly as long as the compaction running beside it, and those seven compactions took 1,488–2,336s instead of the usual ~600s (524 others averaged 587s).

## What happens

- viff's reconciler reads each window of commits with a `FromCommit` watch on `viff` (`LogdStore.Since`, `NoInit: true`, a 15s budget). It drops the watch when the budget runs out and asks again 15s later.
- `openWatch` takes one of the session's 8 read slots (`maxConcurrentReads`, `server/session.go:269`) and keeps it until the replay is done.
- The replay starts with `seedAt` → `scopedDocAt` → `readValueAt` → `storage.Read`, none of which takes a context or watches for an unwatch. `gone()` is checked only before and after the read, never during it.
- So the client's cancel stops nothing on the server. The read runs to the end, holding its slot. Meanwhile the client has started the next attempt, which takes another slot and does the same read.

## Why it matters

- On staging, the failed reads were whole-instance reads at a commit just below a fresh root snapshot. Their base and patches were in the inactive file that compaction was rewriting. Each one ran well past 15s.
- Abandoned reads arrive every 15s, and viff uses one session for everything. So the 8 slots plausibly fill with work nobody will read, and every other read from viff queues behind them.
- That work competes with the compaction for CPU and disk. The compaction then takes 3–4× longer, and the stall ends only when it finishes: within 9s of `compaction complete` in each case.
- The slot pile-up is inferred from the code and the timings, not yet observed. A goroutine dump from docd's pprof (127.0.0.1:9223) during a stall would show it.

## Proposal

Tie a watch's replay to the watch's lifetime:

- Give `openWatch` a context that an unwatch, the session's `done` and a superseding re-watch all cancel.
- Pass that context down through `seedAt`/`readValueAt`/`storage.Read` and the replay's `eachDelta`, so a read checks it between entries (`ReadEntryAt`, `Segments`, `Collect`).
- Release the read slot as soon as the context is cancelled.

The client side (viff) already closes the watch at its budget, so no protocol change is needed: an unwatch would now mean the server stops.

## Related

- ym5vx3z2: compaction rewrites the whole file and runs back to back.
- yr5vx3z2: path snapshots are blocked for the whole of a compaction.
- On the viff side: viff discards a timed-out replay's partial result and retries it unbounded and without backoff: viff 8rpr511ph12kr9e545ng.
