package spltest

import (
	"fmt"
	"testing"
	"time"

	"p3/spl"
)

// BenchmarkMessageCount: messages/s and per command vs. group size 2–32
// (scalability).

const (
	idleWindow   = 20 * time.Second       // long enough to average over many rebroadcasts and clock rounds
	commandCount = 200                    // commands issued back to back
	drainWait    = 100 * time.Millisecond // lets ACKs after the majority's get sent
)

// BenchmarkMessageCount measures how many messages the group sends as it
// grows (C11):
//
//   - leader/s, follower/s, member/s, total/s: messages sent per second while
//     nobody issues a command, by the leader, per follower, per member
//     (leader included) and by the whole group
//   - msgs/command: extra messages for one command issued by a follower
//
// A round takes about 25 s per size, so run it once:
//
//	go test ./spltest -run '^$' -bench MessageCount -benchtime 1x
func BenchmarkMessageCount(b *testing.B) {
	for _, n := range []int{2, 3, 5, 8, 12, 16, 32} {
		b.Run(fmt.Sprintf("members=%d", n), func(b *testing.B) {
			h := NewHarness(b, Options{N: n, SampleEvery: time.Second})
			if !Eventually(5*time.Second, func() bool { return allSynced(h) }) {
				b.Fatal("group never became SYNCED")
			}
			h.WaitReady()

			var idleLeader, idleTotal, cmdMsgs float64 // summed over rounds
			var idleTime time.Duration
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				before, start := h.Net.Sent(), TrueNow()
				time.Sleep(idleWindow)
				leader, total := sentSince(h, before)
				took := TrueNow() - start
				idleLeader += float64(leader)
				idleTotal += float64(total)
				idleTime += took

				cmdMsgs += commandMessages(b, h, float64(total)/took.Seconds())
			}
			b.StopTimer()
			secs := idleTime.Seconds()
			b.ReportMetric(0, "ns/op") // a round is mostly waiting: not meaningful
			b.ReportMetric(idleLeader/secs, "leader/s")
			b.ReportMetric((idleTotal-idleLeader)/secs/float64(n-1), "follower/s")
			b.ReportMetric(idleTotal/secs/float64(n), "member/s")
			b.ReportMetric(idleTotal/secs, "total/s")
			b.ReportMetric(cmdMsgs/float64(b.N), "msgs/command")
		})
	}
}

// commandMessages has a follower issue commandCount commands, each once the
// one before is confirmed, and returns the messages per command. Traffic the
// group sends anyway (idlePerSec) is subtracted.
func commandMessages(b *testing.B, h *Harness, idlePerSec float64) float64 {
	b.Helper()
	s := h.Member("m1").Session
	before, start := h.Net.Sent(), TrueNow()
	for i := 0; i < commandCount; i++ {
		issue := s.Play
		if i%2 == 1 {
			issue = s.Pause
		}
		id, err := issue()
		if err != nil {
			b.Fatalf("command %d: %v", i, err)
		}
		if err := s.WaitConfirmed(id, 3*time.Second); err != nil {
			b.Fatalf("command %d not confirmed: %v", i, err)
		}
	}
	time.Sleep(drainWait)
	_, total := sentSince(h, before)
	idle := idlePerSec * (TrueNow() - start).Seconds()
	return (float64(total) - idle) / commandCount
}

// sentSince returns how many messages the leader and the whole group have
// sent since the counts in before.
func sentSince(h *Harness, before map[string]int) (leader, total int) {
	now := h.Net.Sent()
	for _, m := range h.Members {
		total += now[m.ID] - before[m.ID]
	}
	id := h.Leader().ID
	return now[id] - before[id], total
}

func TestNetworkSent(t *testing.T) {
	n := NewNetwork([]string{"a", "b"})
	send := func(tr spl.Transport, to string) {
		t.Helper()
		if err := tr.Send(to, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	a, b := n.Transport("a"), n.Transport("b")
	send(a, "b")
	n.SetLoss(1) // lost, but still sent
	send(a, "b")
	n.SetLoss(0)
	n.SetDuplicate(1) // arrives twice, but sent once
	send(b, "a")
	before := n.Sent()
	if before["a"] != 2 || before["b"] != 1 {
		t.Errorf("Sent() = %v, want a:2 b:1", before)
	}
	send(a, "b")
	if before["a"] != 2 {
		t.Error("Sent() result changed after a later send, want a copy")
	}
	if a.Send("nobody", nil) == nil || n.Sent()["a"] != 3 {
		t.Errorf("a failed send was counted: %v", n.Sent())
	}
}
