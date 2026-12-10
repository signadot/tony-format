# libctl: TestSlowReadDoesNotBlockAWrite flakes under load: its bound is half a read measured alone

## The defect

`TestSlowReadDoesNotBlockAWrite` (`go-tony/system/libctl/read_blocks_write_test.go`) fails now and then when the machine is busy. It measures how long a root read takes alone, then starts reads on one session and times a write or a ping sent behind them, and fails where that takes more than half the read measured alone: "so it queued".

The read is timed alone and the bound is applied while up to nine reads run at once. On a busy machine the write or ping is slow for want of CPU, not because it waited out a read, and it crosses half a read without queueing. The test's comment says half a read is "a bound neither a busy machine nor a fast one confuses"; under load it does.

## Seen

2026-12-10, on `main` at fe6f2d13, one of six runs of `go test -count=1 ./system/libctl` while four other `go test` runs (`./token ./stream ./parse`) ran beside it:

    --- FAIL: TestSlowReadDoesNotBlockAWrite (2.55s)
        read_blocks_write_test.go:106: alone: root read 45ms, write 1ms, ping 0s
        --- FAIL: TestSlowReadDoesNotBlockAWrite/ping_behind_nine_watch_opens (0.28s)
            read_blocks_write_test.go:150: behind 9: 38ms (read alone 45ms)
            read_blocks_write_test.go:152: behind 9 slow reads took 38ms; a read alone takes 45ms, so it queued

The ping took 38 ms against a bound of about 22 ms, and less than the 45 ms of one read: it is unlikely to have waited one out.

Also once in a whole-suite run of `go test ./...` in `go-tony` the same day, on the branch that became 67a79255: `FAIL system/libctl`, the test not recorded. It did not come back in three later whole-suite runs, nor in five runs of the package alone.

## Not known

- Whether 67a79255 (the tokenizer's refill, signadot/tony-format#23) changes how often it fails. It does not touch the test, and no way it would change what the test checks was found by reading. A run of the test before and after, under load, was started and abandoned without a result.
- How often it fails on an idle machine. Not seen there.

## A fix

Derive the bound from what is being compared: time the read under the same concurrency the case then runs (nine reads at once, for the nine cases), or compare against the time of the reads ahead in that very run, which the test already waits for. A write or ping that queued then takes about as long as they do, and one that did not takes a small part of it, whatever the machine is doing.

Related, the same kind: w1dn9vfbh12ksf3bwsn0 (`TestAWalkDoesNotStopWrites` under full-suite load), 9ekz9nkwh12krc74vnn0 (`TestWatch_EveryRepository`, a fixed wait).