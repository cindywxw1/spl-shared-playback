package spltest

import (
	"sync"
	"testing"
	"time"
)

// Failure tests (I9): the group under a lossy, duplicating, reordering
// network, with commands from two members at once, and across a partition.
// P2 is not checked under loss: a member that misses a STATE applies it late
// on purpose (it seeks to where the video should be), so it cannot apply it
// within 50 ms of the others. P4 and P5 must still hold.

// retry runs cmd on m until a majority confirms it or tries run out. Under
// loss one attempt can fail (no majority, or the confirmation was dropped)
// even though the group is fine.
func retry(t *testing.T, m *Member, cmd func() (uint64, error)) {
	t.Helper()
	for try := 0; try < 10; try++ {
		id, err := cmd()
		if err == nil && m.Session.WaitConfirmed(id, 2*time.Second) == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("%s: command not confirmed after 10 tries", m.ID)
}

// converged reports whether every member holds the leader's state.
func converged(h *Harness) bool {
	want := h.Leader().Session.State()
	for _, m := range h.Members {
		if m.Session.State() != want {
			return false
		}
	}
	return true
}

// waitConverged fails the test unless every member holds the leader's
// state within convergeWindow (P4's limit).
func waitConverged(t *testing.T, h *Harness) {
	t.Helper()
	if !Eventually(convergeWindow, func() bool { return converged(h) }) {
		for _, m := range h.Members {
			t.Logf("%s: %v %+v", m.ID, status(m), m.Session.State())
		}
		t.Fatal("members did not converge on the leader's state")
	}
}

// TestLossDuplicatesReorder: 30% of messages lost, 20% delivered twice, and
// 0-30 ms of random delay so messages arrive out of order. Commands from
// different members still go through, everyone ends on the same state, and
// nobody ever moves back to an older one.
func TestLossDuplicatesReorder(t *testing.T) {
	h := newRejoinGroup(t)
	h.WaitReady() // the leader has heard acks, so it accepts commands
	h.Net.SetSeed(1)
	h.Net.SetLoss(0.3)
	h.Net.SetDuplicate(0.2)
	h.Net.SetDelay(0, 30*time.Millisecond)

	m0, m1, m2 := h.Leader(), h.Member("m1"), h.Member("m2")
	retry(t, m0, m0.Session.Play)
	retry(t, m1, func() (uint64, error) { return m1.Session.Seek(20 * time.Second) })
	retry(t, m2, m2.Session.Pause)
	retry(t, m1, m1.Session.Play)
	waitConverged(t, h)

	time.Sleep(convergeWindow) // so P4 sees every member hold the last version
	for _, check := range []func(*Log) error{CheckP3, CheckP4, CheckP5} {
		if err := check(h.Log); err != nil {
			t.Error(err)
		}
	}
}

// TestSimultaneousCommands: m1 and m2 seek to different places at the same
// moment. The leader orders them, so both are confirmed and every member
// ends on the same one of the two, never a mix.
func TestSimultaneousCommands(t *testing.T) {
	h := newRejoinGroup(t)
	play(t, h)

	var wg sync.WaitGroup
	for _, c := range []struct {
		id  string
		pos time.Duration
	}{{"m1", 10 * time.Second}, {"m2", 20 * time.Second}} {
		m := h.Member(c.id)
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := m.Session.Seek(c.pos)
			if err != nil {
				t.Errorf("%s Seek: %v", m.ID, err)
				return
			}
			if err := m.Session.WaitConfirmed(id, 2*time.Second); err != nil {
				t.Errorf("%s WaitConfirmed: %v", m.ID, err)
			}
		}()
	}
	wg.Wait()
	waitConverged(t, h)

	if pos := h.Leader().Session.State().AnchorPos; pos != 10*time.Second && pos != 20*time.Second {
		t.Errorf("group anchored at %v, want 10s or 20s", pos)
	}
	time.Sleep(catchUp + time.Second) // past P1 and P4's grace
	checkAll(t, h)
}

// TestPartitionThenHeal: m2 is cut off and misses a seek; the majority keeps
// working. After the heal m2 catches up, and the whole run, partition
// included, passes every checker.
func TestPartitionThenHeal(t *testing.T) {
	h := newRejoinGroup(t)
	play(t, h)
	cutOffAndChange(t, h, 30*time.Second)

	h.Net.Heal()
	if !Eventually(rejoinTimeout, func() bool { return rejoined(h) }) {
		t.Fatal("m2 not back after the heal")
	}
	time.Sleep(catchUp + time.Second) // past P1 and P4's grace
	checkAll(t, h)
}
