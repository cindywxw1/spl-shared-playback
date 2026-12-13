# P3 Sprint 1 Summary

| **Sprint** | [1] |
|---|---|
| **Partner 1** | [Cindy Wang, xinwanw] |
| **Partner 2** | [Iris Chen, irischen] |
| **Commit summarized** | [ab6c676] |

## 1. Sprint goals and status

| **Goal** | **Status** |
|---|---|
| Test Harness | Done: fake network (delay, jitter, send, receive, partiton, heal, loss, dedupe), true time log, virtaul clocks, fake player. In progress:  logging from fake player (small task moved to sprint 2) |
| Clock sync + playback w/ fixed leader | Done: replication path, hardcoded fixed leader (first/zeroeth member), leader polling with averaging. 
| Tests for P1-P5 | Done: Unit tests for replication passing (checks mostlu P5 and some of P1/P2). Checker not done, dependent on harness; moved to sprint 2. |

We also recognized after feedback that our scope was ambitious and decided to  make leader election and failover a stretch goal, which will allow us to allocate more time towards some of the unfinished goals in this sprint. 

## 2. Core component (Goal 1)

*In 1-2 paragraphs, explain the current status of your core component. Some things you should highlight are the following:*

- *What design decisions did you make, and why?* -
- *Did you make any changes to your specification from your proposal? If so, why?* -
- *How do you plan on implementing the remaining parts of your core component?*

 SPL replicates one small playback state record rather than a log, so duplicates and late messages are handled by comparing versions (epoch and seq num) and ignoring anything not newer. Members never directly exchange positions: each computes the video position from the state and the shared group clock, so two members with the same state and the same group time show the same frame. The leader schedules each command 100 ms ahead so members switch together, and a member that receives a state late seeks straight to the correct position. Group time comes from Berkeley-style sync, where the leader polls members every 2 seconds, averages their readings, and sends each member an adjustment (not handling slewing, outliers, etc yet). As mentioned in Section 1, we made leader election and failover a stretch goal, which removes P6 and P7 from the required set; this was mainly due to our reevaluation on how much we think we will be able to complete with the time remaining in the semester. Remaining work is slewing, outlier discard and the error bound in clock sync, the leader’s periodic state rebroadcast for loss recovery, the correction loop, and acks with majority confirmation.

## 3. Correctness testing (Goal 2)

We have unit tests that call the handlers directly and cover version ordering with stale and duplicate rejection (P5), the position formula, sequence numbers, the leader broadcasting to everyone but itself, and non-leaders ignoring commands. Separate tests cover the true-time log (ordering, copy isolation, concurrent writes). These do not verify P1 to P4, which depend on timing and on comparing members, so they need the checker, which was not completed in this sprint. P4 under message loss also needs the leader’s periodic state rebroadcast. In sprint 2, we will finish logging from the fake player and sampling members, then write the checker  and run end-to-end scenarios.

## 4. Performance evaluation (Goal 2)

Benchmark code is not started yet. We will be measuring skew vs. delay/jitter, command delay, rejoin time, messages per member per second vs. group size, leader failover time (if implemented). The baseline is a version that applies commands as soon as they arrive. 

## 5. Demonstration application (Goal 3)

Not started.

## 6. Who did what

*Summarize each partner's main contributions this sprint.*

| **Partner** | **Main contributions this sprint** |
|---|---|
| Cindy | Virtual clock, fake player, Berkeley clock sync (poll, reply, average, adjust), message encode/decode and receive loop, Join startup, shared structs and file layout |
| Iris | Fake network, replication, replication unit tests, log + tests |

## 7. Goals for the next sprint

*List concrete goals that we can check in your next submission, with an owner for each. For the Sprint 2 summary, cover what you will finish before your presentation and final artifacts, and what you will cut if time runs short.*

| **Goal** | **Owner** |
|---|---|
| Sprint 1 Remaining Tasks: Checker | Iris |
| Sprint 1 Remaining Tasks: Tests for clock sync, virtual clock and fake player on the fake network | Cindy |
| Basic demo app | Iris |
| Rejoin | Cindy |
| Benchmarks | Both |
| Leader Failover + election | Stretch goal - Iris |


## 8. Risks and questions for course staff

- Is it okay if we need to further narrow scope, given that our core component is fully fleshed out? We're considering removing one component (leader failover) following proposal feedback that our current goal was ambigious.
- As asked on Ed, we were wondering whether there would be some kind of rubric or general weighting of credit for P3, especially since we don't have examples of past projects? Also, the examples in the P3 document were said only to be meant to get us thinking and wouldn't be considered fully fleshed out.
