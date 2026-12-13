package spltest

import (
	"testing"
	"time"

	"p3/spl"
)

// Crash rejoin: a member's process dies and starts again with the same ID
// and no memory of the group.

// waitRejoined fails the test unless m2 is back within rejoinTimeout (P9).
func waitRejoined(t *testing.T, h *Harness) {
	t.Helper()
	start := time.Now()
	if !Eventually(rejoinTimeout, func() bool { return rejoined(h) }) {
		m2 := h.Member("m2")
		_, bound := m2.Session.GroupNow()
		t.Fatalf("m2 not rejoined after %v: status=%v bound=%v state=%+v leader=%+v leaderView=%v",
			rejoinTimeout, status(m2), bound, m2.Session.State(), h.Leader().Session.State(),
			h.Leader().Session.Members())
	}
	t.Logf("m2 rejoined in %v", time.Since(start))
}

// confirm fails the test unless m's command returned by cmd is confirmed.
func confirm(t *testing.T, m *Member, cmd func() (uint64, error)) {
	t.Helper()
	id, err := cmd()
	if err != nil {
		t.Fatalf("%s command: %v", m.ID, err)
	}
	if err := m.Session.WaitConfirmed(id, 2*time.Second); err != nil {
		t.Fatalf("%s WaitConfirmed: %v", m.ID, err)
	}
}

// groupShift is how far the leader's group time is from true time.
func groupShift(h *Harness) time.Duration {
	gt, _ := h.Leader().Session.GroupNow()
	return gt - TrueNow()
}

// TestRejoinAfterCrash kills m2 mid-video, changes the state while it is
// down, restarts it, and checks that it catches up on state, clock and
// player position within rejoinTimeout without breaking any property.
func TestRejoinAfterCrash(t *testing.T) {
	h := newRejoinGroup(t)
	play(t, h)

	m2 := h.Member("m2")
	h.Crash("m2")
	// the leader must notice
	if !Eventually(5*time.Second, func() bool {
		return h.Leader().Session.Members()["m2"] == spl.DISCONNECTED
	}) {
		t.Fatal("leader never saw m2 as DISCONNECTED")
	}
	// and the other two keep working
	confirm(t, h.Leader(), func() (uint64, error) { return h.Leader().Session.Seek(30 * time.Second) })

	h.Restart(t, "m2", m2.Clock)
	if st := status(m2); st == spl.SYNCED {
		t.Fatal("m2 SYNCED right after restart, before any clock sync")
	}
	waitRejoined(t, h)

	// the new player is moved to the group's position
	if !Eventually(catchUp, func() bool {
		pos, _ := m2.Player.Position()
		target, _, _ := m2.Session.Position()
		gap := pos - target
		return gap < positionSkew && gap > -positionSkew
	}) {
		t.Fatal("m2's player did not reach the group position")
	}

	time.Sleep(catchUp + time.Second) // past P1 and P4's grace, so they compare m2 too
	checkAll(t, h)
}

// TestCommandAfterRestart: a restarted member's first command is a new
// command, even though it issued one before the crash too. It restarts
// right away, before the leader has noticed.
func TestCommandAfterRestart(t *testing.T) {
	h := newRejoinGroup(t)
	h.WaitReady()
	m2 := h.Member("m2")
	confirm(t, m2, func() (uint64, error) { return m2.Session.Seek(10 * time.Second) })

	h.Crash("m2")
	h.Restart(t, "m2", m2.Clock)
	waitRejoined(t, h)

	confirm(t, m2, func() (uint64, error) { return m2.Session.Seek(60 * time.Second) })
	if got := h.Leader().Session.State().AnchorPos; got != 60*time.Second {
		t.Fatalf("command was confirmed but the group is at %v, want 1m0s", got)
	}
}

// TestRestartKeepsGroupTime: a member that comes back with its clock 3 s
// off adopts group time. It must not drag the others toward its clock.
func TestRestartKeepsGroupTime(t *testing.T) {
	h := newRejoinGroup(t)
	play(t, h)
	m2 := h.Member("m2")
	before := groupShift(h)

	h.Crash("m2")
	h.Restart(t, "m2", NewVClock(m2.Clock.Now()+3*time.Second, 0))
	waitRejoined(t, h)
	time.Sleep(catchUp + time.Second)

	moved := groupShift(h) - before
	if moved > positionSkew || moved < -positionSkew {
		t.Errorf("group time moved by %v when m2 restarted, max %v", moved, positionSkew)
	}
	checkAll(t, h)
}

// checkAll runs every checker on h's log.
func checkAll(t *testing.T, h *Harness) {
	t.Helper()
	for _, check := range []func(*Log) error{CheckP1, CheckP2, CheckP3, CheckP4, CheckP5} {
		if err := check(h.Log); err != nil {
			t.Error(err)
		}
	}
}
