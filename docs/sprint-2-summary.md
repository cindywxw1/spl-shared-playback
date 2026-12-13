# P3 Sprint 2 Summary

| **Sprint** | [2] |
|---|---|
| **Partner 1** | [Cindy Wang, xinwanw] |
| **Partner 2** | [Iris Chen, irischen] |
| **Commit summarized** | [7a644ba] |

## 1. Sprint goals and status

| **Goal** | **Status** |
|---|---|
| Sprint 1 remaining: Checker | In progress: P2, P4, P5 done. P1 and P3 not finished yet |
| Sprint 1 remaining: Tests for clock sync, virtual clock, fake player | Done. Failure tests (delay/jitter, drift) not finished yet |
| Clock sync + replication | Done |
| Rejoin | Done, with a test |
| Benchmarks | In progress: rejoin time done |
| Basic demo app | In progress: CLI works, no mpv yet |

We didn't get to the failure tests and the last two checkers because finishing the core took most of the sprint (and the failure tests need the checkers anyway). They're the first thing we're doing next sprint.

## 2. Core component (Goal 1)

*In 1-2 paragraphs, explain the current status of your core component. Some things you should highlight are the following:*

- *What design decisions did you make, and why?* -
- *Did you make any changes to your specification from your proposal? If so, why?* -
- *How do you plan on implementing the remaining parts of your core component?*

Clock sync is done now. The leader throws out readings that came back way slower than the rest, so one bad link can't drag everyone off. Small corrections (up to 100 ms) get slewed in slowly so time never jumps backwards, and bigger ones just jump. Each member also tracks how wrong its clock could be, and uses that to say whether it's SYNCED, RESYNCING, or DISCONNECTED (no word from the leader for 3 s). Position() and Members() are done too. On the replication side, commands get confirmed by a majority, and the leader resends the state every 500 ms so lost messages don't matter. Rejoin basically came for free: a member that was cut off just picks up the next resend and is back in sync. One thing we noticed is a big correction (over 100 ms) can still make time jump back once. What's left is the correction loop, hooking up mpv, and rejoining after a crash.

## 3. Correctness testing (Goal 2)

We have unit tests for all the clock sync math (averaging, dropping outliers, slewing, the error bound, status changes), plus Position(), Members(), the virtual clock and the fake player. On the fake network, the P2, P4 and P5 checkers pass on a run with play, seek and pause. We also have a test that cuts a member off, changes the state while it's gone, and checks it's back in sync within 5 s. Still to do: the P1 and P3 checkers and the delay/drift failure tests.

## 4. Performance evaluation (Goal 2)

So far we measured rejoin time (how long after a partition heals until the member is back in sync), with 3 members on different clock offsets and drifts:

| **Metric** | **Result (5 rounds)** |
|---|---|
| Mean | 243 ms |
| Worst | 502 ms |

The worst case is about one resend interval, which makes sense. Run it with `cd src && go test ./spltest -run '^$' -bench Rejoin -benchtime 5x`. Next we want skew vs. delay, command delay, and message count vs. group size.

## 5. Demonstration application (Goal 3)

We have a terminal CLI that runs one member per process over real UDP (play, pause, seek, status, members). No mpv yet. For the demo we want three players in sync, then cut one off and show it come back.

## 6. Who did what

*Summarize each partner's main contributions this sprint.*

| **Partner** | **Main contributions this sprint** |
|---|---|
| Cindy | Clock sync, Position(), Members(), rejoin, unit tests, rejoin benchmark |
| Iris | Replication, harness + logging, P2/P4/P5 checkers, UDP transport, demo CLI |

## 7. Goals for the next sprint

*List concrete goals that we can check in your next submission, with an owner for each. For the Sprint 2 summary, cover what you will finish before your presentation and final artifacts, and what you will cut if time runs short.*

| **Goal** | **Owner** |
|---|---|
| P1 and P3 checkers | Iris |
| Failure tests | Cindy |
| Correction loop | Cindy |
| mpv + demo | Iris |
| Rejoin after crash | Cindy |
| More benchmarks | Both |
| Leader Failover + election | Stretch goal |

If we run out of time, we'll cut failover first, then crash rejoin.

## 8. Risks and questions for course staff

- mpv might take longer than we think, but the CLI demo works as a backup.
- Is a fixed leader okay for the core component now that failover is a stretch goal?
