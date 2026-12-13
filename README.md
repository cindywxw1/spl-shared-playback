# SPL: Shared Playback Library

By Cindy Wang and Iris Chen. Originally built as an open-ended project for CMU 15-440 (Distributed Systems), Fall 2026; shared publicly with course staff permission and both authors' agreement.

SPL is a Go library that keeps a video's play / pause / seek timeline in sync across a group of machines, so every member shows the same frame at the same real-world moment. The demo app, `cmd/spl`, is a small watch party: each person runs one member, and a command typed on any connected member happens on all of them.

## Key ideas

1. **One small replicated record, not a log.** Every member holds a `PlaybackState`: version (`Epoch`, `Seq`), `Playing`, `AnchorPos`, `AnchorTime`, `Rate`. The position is computed, never sent: `AnchorPos + (groupNow - AnchorTime) × Rate` while playing, `AnchorPos` while paused. Two members with the same state and the same group time show the same frame (`spl/replication.go`, `PositionAt`).
2. **A shared group clock with an honest error bound.** The leader runs Berkeley-style sync every 2 s. It polls every member, corrects each reading by rtt/2, drops readings whose rtt/2 is over 3× the best, averages the rest, and sends each member its adjustment. Corrections of 100 ms or less are slewed at 5%, so group time never jumps backwards; bigger ones step as slewing would take multiple seconds (`spl/clocksync.go`).
3. **A fixed leader orders commands and schedules them in the future.** Any member can call `Play`/`Pause`/`Seek`. The leader gives the command the next `Seq` and sets `AnchorTime = groupNow + 100 ms`. It broadcasts the full new state, and every member applies it at that group time. A member that gets the state late seeks straight to the correct position (`spl/replication.go`).
4. **Loss tolerance through versions and rebroadcast.** The leader rebroadcasts the current state every 500 ms. Members adopt a state only if it is `Newer`, so duplicates, reordering and stale messages are harmless. A command is confirmed once a majority (leader included) has ACKed it. Followers retry unconfirmed commands every 200 ms, about 1 s in total.
5. **A correction loop keeps the real player on target.** Every 100 ms each member compares its player's position with the target. A gap over 200 ms is fixed by seeking. A gap of 10–200 ms is fixed by changing the speed by up to 5%. A gap under 10 ms is left alone (`spl/correction.go`).
6. **Status says how much to trust a member.** A member is `SYNCED` when its bound is 25 ms or less and it has heard the leader in the last 1 s. It is `RESYNCING` otherwise, and `DISCONNECTED` after 3 s of silence from the leader or on a media mismatch. `Members()` shares every member's status through the leader's rebroadcasts.

### Interface (`spl/spl_api.go`)

```go
func Join(cfg Config, trans Transport, clk Clock) (Session, error)

Play() / Pause() / Seek(pos) (cmdID uint64, err error)  
WaitConfirmed(id, timeout) error // blocks until a majority has acked command id. Returns ErrTimeout if the timeout passes or the session is left first.
Position() (pos, uncertainty time.Duration, st Status)
GroupNow() (t, uncertainty time.Duration)
State() PlaybackState
Members() map[string]Status
AttachPlayer(p Player) // hands SPL the local player. From then on SPL applies each new state to it and its correction loop keeps it on the group position.
Leave()
```

`Transport`, `Clock` and `Player` are interfaces. The real ones are UDP, the monotonic system clock and mpv. The test harness swaps in a fake network, virtual clocks and a fake player, so the same library code runs in both.

## Failure model

**Tolerated**
- Message loss, duplication, reordering and delay. Up to 30% loss and 20% duplication are tested.
- Partitions that later heal. The majority side keeps accepting commands. The minority keeps playing its last state, reports `DISCONNECTED`, and catches up after the heal.
- Crash and restart of any non-leader member. It comes back with the same ID and no memory, gets the state from the next rebroadcast, and adopts group time without dragging the others' clocks toward its own.
- Clock offset and drift up to 200 ppm. Players that run up to 1% fast or slow are also tested.
- (Detected, not tolerated) A member with a different video file. Its `MediaHash` doesn't match, so it is refused at `Join`, or reports `DISCONNECTED` if the mismatch is found later.

**Not tolerated**
- Leader crash. There is no election, so a dead leader means no new commands. Members keep playing their last state and report `RESYNCING`, then `DISCONNECTED`.
- Byzantine members.
- All members crashing at once. State is held only in memory.

## Differences from the proposal

- **Fixed leader.** Leader election and failover became a stretch goal in sprint 1 (see `docs/sprint-1-summary.md`), so P6 (one leader per epoch) and P7 (confirmed commands survive leader failure) are out of scope. `Epoch` is kept in the state so a future leader's states would win.
- **Late states.** P2 holds for members that receive the state before its scheduled time, which is when the leader → member delay is under 100 ms and the first copy isn't lost. A member that gets it late applies it immediately at the correct position, so P1 and P4 still hold after a short catch-up.
- **No apply-on-arrival baseline.** The baseline version and the random failure schedules from the evaluation plan were not built.

## Where each property lives

| Property | Implemented in | Checked by |
|---|---|---|
| P1 same position (50 ms) | `correction.go` | `CheckP1`; `TestDriftAllCheckers`, `TestJitterAllCheckers`, crash and partition tests |
| P2 switch together (50 ms) | `replication.go` (`scheduleLead`, `schedule`) | `CheckP2`; `BenchmarkSkew` (switch metric) |
| P3 honest clock error | `clocksync.go` (`boundLocked`, `statusLocked`) | `CheckP3`; `TestJitterAllCheckers`, `TestDriftAllCheckers` |
| P4 agreement (2 s) | `replication.go` (`rebroadcastLoop`, `handleState`) | `CheckP4`; `TestLossDuplicatesReorder`, `TestPartitionThenHeal` |
| P5 no going back | `Newer`, `handleState` | `CheckP5`; every failure test |
| P8 commands go through (1 s) | `submit`, `retry`, `canReachMajority` | `spl_test.go` (`TestSubmitRetries`, `TestMemberNoMajorityWhenLeaderSilent`); `BenchmarkCommandDelay` |
| P9 rejoin (5 s) | rebroadcast + clock sync (`finishRoundLocked`) | `TestRejoinAfterHeal`, `TestRejoinAfterCrash`, `TestRestartKeepsGroupTime`; `BenchmarkRejoin` |

The checkers (`spltest/checker.go`) judge a ground-truth log rather than trusting the library. Every member event is stamped with the harness's true time. Samples record each member's group time, bound, status, state and real player position. Player calls are logged as they happen.

## Code layout

```
src/
  spl/            the library
    spl_api.go      public types and interfaces
    spl_impl.go     Join, session struct, queries
    replication.go  commands, states, ACKs, confirmation, retries, scheduling
    clocksync.go    Berkeley sync, slewing, error bound, status
    correction.go   player correction loop
    members.go      Members() status sharing
    media.go        media hash check
    message.go      wire format (JSON) and receive loop
    udp.go, clock.go  real Transport and Clock
  spltest/        test harness, checkers, end-to-end tests, benchmarks
    harness.go      starts N members in one process, samples them into the log
    fakenet.go      fake network: delay, loss, duplication, partition, restart
    vclock.go       virtual clock with offset and drift
    fakeplayer.go   fake player (with optional drift) that logs every call
    checker.go      CheckP1–CheckP5
  cmd/spl/        demo CLI: UDP, mpv over JSON IPC, console player, disconnect
```

## Requirements

- Go 1.22 or newer. Only the standard library is used.
- mpv, only to play a real video: `brew install mpv` on macOS. Without `-video`, a console player prints each call SPL makes.

## Running the tests

From `src/`:

```bash
go test ./...                                    # everything, about 90 s
go test ./spltest -run 'Loss|Partition|Crash|Jitter|Drift' -v   # failure tests only
go test ./spl -v                                 # library unit tests
```

## Running the demo

Build once from `src/`:

```bash
go build -o splcli ./cmd/spl
```

Three members on one machine, one terminal each:

```bash
./splcli -id m0 -leader m0 -peers m0=127.0.0.1:9000,m1=127.0.0.1:9001,m2=127.0.0.1:9002
./splcli -id m1 -leader m0 -peers m0=127.0.0.1:9000,m1=127.0.0.1:9001,m2=127.0.0.1:9002
./splcli -id m2 -leader m0 -peers m0=127.0.0.1:9000,m1=127.0.0.1:9001,m2=127.0.0.1:9002
```

To use separate laptops, replace `127.0.0.1` with each machine's LAN IP and use the same `-peers` everywhere. Add `-video movie.mp4` to drive mpv; every member needs the same file. Add `-tick 1s` to print the position every second.

Once a member prints `ready`, type:

| Command | What it shows |
|---|---|
| `play`, `pause`, `seek 60` | the command is confirmed and every member's player switches at the same timestamp (P2, P8) |
| `status` | status, position ± uncertainty, version |
| `members` | every member's status as the leader sees it |
| `disconnect` on m2 | m2 goes `RESYNCING` → `DISCONNECTED`; the others still accept commands (majority) |
| `play` on m2 while disconnected | fails fast: can't reach a majority (P8) |
| `seek` on m0, then `reconnect` on m2 | m2 catches up to the new state and is `SYNCED` again within a few seconds (P4, P9) |
| `quit` on m2, then start it again | crash and restart with no memory; it rejoins (P9) |

## Benchmarks

From `src/`. Each runs for a while, so they use a fixed count:

```bash
go test ./spltest -run '^$' -bench CommandDelay -benchtime 50x   # confirm and change latency vs. one-way delay
go test ./spltest -run '^$' -bench Skew -benchtime 1x            # player skew, steady and at a switch, vs. delay and jitter (~35 s per setting)
go test ./spltest -run '^$' -bench MessageCount -benchtime 1x    # messages/s vs. group size 2–32 (~25 s per size)
go test ./spltest -run '^$' -bench Rejoin -benchtime 5x          # time to SYNCED after a partition heals
```

Results are reported as custom metrics in ms (mean, p95, worst) or messages per second.

***

## An on-track project should achieve the following goals at each sprint

| Area | Sprint 1 | Sprint 2 |
|---|---|---|
| Core component | Normal-case operation working end to end. | Failure handling implemented for the stated failure model. Recovery paths exercised. |
| Testing | A harness that can inject the faults in the failure model, with at least a few tests that check specification properties. | A set of tests for each failure mode in the failure model, checking specification properties rather than only "didn't crash". |
| Benchmarks | Metrics chosen; benchmark code started. | Benchmarks produce numbers that vary a meaningful parameter (load, cluster size, fault rate). |
| Demo app | Not started is fine. | Started, small, and able to demonstrate fault tolerance. |
