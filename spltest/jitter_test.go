package spltest

import (
	"testing"
	"time"

	"p3/spl"
)

// Failure tests: network delay and jitter, and clocks and players
// running at the wrong speed, with every checker run on the result.
// Timing failures with all checkers (P1–P5): 1–10 ms jitter, and clocks that
// start offset and drift 200 ppm while players run 1% fast or slow.

// syncedShare is the fraction of SAMPLE events in which the member was
// SYNCED. P1, P2 and P4 only judge SYNCED members, so a run where nobody
// stayed SYNCED would pass them without testing anything.
func syncedShare(l *Log) float64 {
	var synced, all int
	for _, e := range l.Events() {
		if e.Kind != SAMPLE {
			continue
		}
		all++
		if e.Status == spl.SYNCED {
			synced++
		}
	}
	if all == 0 {
		return 0
	}
	return float64(synced) / float64(all)
}

// TestJitterAllCheckers: every message takes 1-10 ms (Wi-Fi-like jitter),
// so they arrive out of order and clock readings are off by up to rtt/2.
// Commands from each member still apply together (the leader schedules them
// 100 ms ahead, more than any delay) and every property holds. Much more
// jitter pushes clock bounds past the 25 ms SYNCED limit, and members
// correctly report RESYNCING instead.
func TestJitterAllCheckers(t *testing.T) {
	h := newRejoinGroup(t)
	h.WaitReady()
	h.Net.SetSeed(2)
	h.Net.SetDelay(time.Millisecond, 10*time.Millisecond)

	m0, m1, m2 := h.Leader(), h.Member("m1"), h.Member("m2")
	retry(t, m0, m0.Session.Play)
	time.Sleep(time.Second)
	retry(t, m1, func() (uint64, error) { return m1.Session.Seek(20 * time.Second) })
	time.Sleep(time.Second)
	retry(t, m2, m2.Session.Pause)
	time.Sleep(time.Second)
	retry(t, m1, m1.Session.Play)
	waitConverged(t, h)
	time.Sleep(catchUp + time.Second) // past P1 and P4's grace

	if share := syncedShare(h.Log); share < 0.9 {
		t.Errorf("members SYNCED in only %.0f%% of samples; the checkers had little to judge", share*100)
	}
	checkAll(t, h)
}

// TestDriftAllCheckers: clocks start up to half a second apart and drift at
// 200 ppm in opposite directions, and players run 1% fast or slow. Clock sync
// keeps group time together and the correction loop keeps players on
// target, through a seek, for 10 seconds.
func TestDriftAllCheckers(t *testing.T) {
	h := NewHarness(t, Options{
		N:       3,
		Offsets: []time.Duration{0, 500 * time.Millisecond, -400 * time.Millisecond},
		Drifts:  []float64{100e-6, 200e-6, -200e-6},
	})
	h.Member("m0").Player.SetDrift(0.005)
	h.Member("m1").Player.SetDrift(0.01)
	h.Member("m2").Player.SetDrift(-0.01)
	if !Eventually(5*time.Second, func() bool { return allSynced(h) }) {
		t.Fatal("group never became SYNCED")
	}
	play(t, h)

	time.Sleep(5 * time.Second)
	retry(t, h.Member("m2"), func() (uint64, error) { return h.Member("m2").Session.Seek(time.Minute) })
	time.Sleep(5 * time.Second) // uncorrected, m1 and m2 would be 200 ms apart by now

	checkAll(t, h) // P1 compares the players' real positions
}
