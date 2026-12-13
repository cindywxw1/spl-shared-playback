package spltest

import (
	"testing"
	"time"

	"p3/spl"
)

// rejoinTimeout is how long a healed member may take to be SYNCED again (P9).
const rejoinTimeout = 5 * time.Second

// newRejoinGroup starts 3 members with different offsets and drifts and
// waits until all of them are SYNCED.
func newRejoinGroup(tb testing.TB) *Harness {
	tb.Helper()
	h := NewHarness(tb, Options{
		N:       3,
		Offsets: []time.Duration{0, 40 * time.Millisecond, -30 * time.Millisecond},
		Drifts:  []float64{0, 200e-6, -200e-6},
	})
	if !Eventually(5*time.Second, func() bool { return allSynced(h) }) {
		tb.Fatal("group never became SYNCED")
	}
	return h
}

// cutOffAndChange partitions m2 away until it is DISCONNECTED, then has the
// leader seek to pos so m2 misses a state change while it is away.
func cutOffAndChange(tb testing.TB, h *Harness, pos time.Duration) {
	tb.Helper()
	m2 := h.Member("m2")
	h.Net.Partition([]string{"m0", "m1"}, []string{"m2"})
	if !Eventually(5*time.Second, func() bool { return status(m2) == spl.DISCONNECTED }) {
		tb.Fatalf("m2 status = %v during partition, want DISCONNECTED", status(m2))
	}

	// the majority side keeps working while m2 is away
	id, err := h.Leader().Session.Seek(pos)
	if err != nil {
		tb.Fatalf("Seek: %v", err)
	}
	if err := h.Leader().Session.WaitConfirmed(id, 2*time.Second); err != nil {
		tb.Fatalf("WaitConfirmed during partition: %v", err)
	}
}

// rejoined reports whether m2 is SYNCED, has the leader's state, and the
// leader sees it as SYNCED.
func rejoined(h *Harness) bool {
	m2 := h.Member("m2")
	return status(m2) == spl.SYNCED &&
		m2.Session.State() == h.Leader().Session.State() &&
		h.Leader().Session.Members()["m2"] == spl.SYNCED
}

// TestRejoinAfterHeal cuts m2 off long enough to be DISCONNECTED, changes the
// playback state while it is away, then heals and checks that m2 catches up
// on the state and is SYNCED again within rejoinTimeout.
func TestRejoinAfterHeal(t *testing.T) {
	h := newRejoinGroup(t)
	cutOffAndChange(t, h, 30*time.Second)

	h.Net.Heal()
	start := time.Now()
	ok := Eventually(rejoinTimeout, func() bool { return rejoined(h) })
	took := time.Since(start)
	if !ok {
		m2 := h.Member("m2")
		_, bound := m2.Session.GroupNow()
		t.Fatalf("m2 not rejoined after %v: status=%v bound=%v state=%+v leader=%+v leaderView=%v",
			took, status(m2), bound, m2.Session.State(), h.Leader().Session.State(),
			h.Leader().Session.Members())
	}
	t.Logf("m2 rejoined in %v", took)
}

// BenchmarkRejoin measures how long a member takes to be SYNCED again after
// a partition heals (C11). Only the time from Heal() until rejoined counts;
// each partition takes about 3 s of setup, so run it with a fixed count:
//
//	go test ./spltest -run '^$' -bench Rejoin -benchtime 5x
func BenchmarkRejoin(b *testing.B) {
	h := newRejoinGroup(b)
	var worst time.Duration
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		cutOffAndChange(b, h, time.Duration(i+1)*time.Second)
		b.StartTimer()

		start := time.Now()
		h.Net.Heal()
		if !Eventually(rejoinTimeout, func() bool { return rejoined(h) }) {
			b.Fatalf("m2 not rejoined within %v (round %d)", rejoinTimeout, i)
		}
		if took := time.Since(start); took > worst {
			worst = took
		}
	}
	b.ReportMetric(float64(worst)/float64(time.Millisecond), "worst-ms")
}

// status returns m's own status.
func status(m *Member) spl.Status {
	_, _, st := m.Session.Position()
	return st
}

// allSynced reports whether every member reports itself SYNCED.
func allSynced(h *Harness) bool {
	for _, m := range h.Members {
		if status(m) != spl.SYNCED {
			return false
		}
	}
	return true
}
