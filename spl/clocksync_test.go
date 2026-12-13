package spl

// Clock sync unit tests: rtt/2 correction, averaging and outlier dropping,
// step vs. slew (group time never goes backwards), restarted members not
// averaged in once formed, the error bound (P3), SYNCED/RESYNCING/DISCONNECTED
// status, Position uncertainty, and Members().

import (
	"testing"
	"time"
)

const ms = time.Millisecond

// syncedSession returns member id, already synced once with offset 0 and
// the given bound, that has just heard from the leader.
func syncedSession(t *testing.T, id string, bound time.Duration) (*session, *stubClock) {
	t.Helper()
	s, clk, _ := newTestSession(t, id)
	s.adjustLocked(clk.now, 0, bound)
	s.lastHeard = clk.now
	return s, clk
}

// offsetAt returns the offset in effect at the stub clock's current time.
func offsetAt(s *session, clk *stubClock) time.Duration {
	return s.offsetLocked(clk.now)
}

// --- poll round (leader) ---

func TestClockReplyCorrectsForRTT(t *testing.T) {
	s, clk, _ := newTestSession(t, "A")
	s.pollID = 1
	s.pollSent = clk.now
	clk.now += 20 * ms // rtt = 20 ms

	// B read its clock halfway through the round trip, 30 ms ahead of A
	s.handleClockReply("B", message{Type: CLOCK_REPLY, PollID: 1, Clock: s.pollSent + 10*ms + 30*ms})

	r := s.readings["B"]
	if r.diff != 30*ms || r.half != 10*ms {
		t.Fatalf("reading = %+v, want diff 30ms half 10ms", r)
	}
}

func TestClockReplyFromOldRoundIgnored(t *testing.T) {
	s, clk, _ := newTestSession(t, "A")
	s.pollID = 2
	s.pollSent = clk.now
	s.handleClockReply("B", message{Type: CLOCK_REPLY, PollID: 1, Clock: clk.now})
	if len(s.readings) != 0 {
		t.Fatalf("readings = %v, want none", s.readings)
	}
}

func TestFinishRoundAveragesWithLeader(t *testing.T) {
	s, clk, _ := newTestSession(t, "A")
	s.readings["B"] = clockReading{diff: 30 * ms, half: 1 * ms}
	s.readings["C"] = clockReading{diff: 0, half: 2 * ms}

	adj := s.finishRoundLocked()

	// average of A=0, B=30, C=0 is 10 ms
	if adj["B"].Adjust != -20*ms || adj["C"].Adjust != 10*ms {
		t.Fatalf("adjusts B=%v C=%v, want -20ms and +10ms", adj["B"].Adjust, adj["C"].Adjust)
	}
	// member bound = its own rtt/2 + the leader's bound (worst kept rtt/2 = 2 ms)
	if adj["B"].Bound != 3*ms || adj["C"].Bound != 4*ms {
		t.Fatalf("bounds B=%v C=%v, want 3ms and 4ms", adj["B"].Bound, adj["C"].Bound)
	}
	// first sync steps, so the leader is at the average right away
	if got := offsetAt(s, clk); got != 10*ms {
		t.Fatalf("leader offset = %v, want 10ms", got)
	}
}

func TestFinishRoundDropsOutlier(t *testing.T) {
	s, _, _ := newTestSession(t, "A")
	s.readings["B"] = clockReading{diff: 30 * ms, half: 2 * ms}
	s.readings["C"] = clockReading{diff: 900 * ms, half: 100 * ms} // slow path: dropped

	adj := s.finishRoundLocked()

	// only A=0 and B=30 count, so the average is 15 ms
	if adj["B"].Adjust != -15*ms {
		t.Fatalf("B adjust = %v, want -15ms", adj["B"].Adjust)
	}
	// C is still moved to the average, with its own large bound
	if adj["C"].Adjust != -885*ms || adj["C"].Bound != 102*ms {
		t.Fatalf("C adjust=%v bound=%v, want -885ms and 102ms", adj["C"].Adjust, adj["C"].Bound)
	}
}

func TestClockAdjustOnlyFromLeader(t *testing.T) {
	s, _, _ := newTestSession(t, "B")
	s.handleClockAdjust("C", message{Type: CLOCK_ADJUST, Adjust: 50 * ms, Bound: ms})
	if s.synced || s.offset != 0 {
		t.Fatal("adjust from a non-leader was applied")
	}
}

// --- stepping and slewing (every member) ---

func TestFirstAdjustSteps(t *testing.T) {
	s, clk, _ := newTestSession(t, "B")
	s.handleClockAdjust("A", message{Type: CLOCK_ADJUST, Adjust: 5 * ms, Bound: ms})
	if got := offsetAt(s, clk); got != 5*ms {
		t.Fatalf("offset = %v, want 5ms at once", got)
	}
}

func TestLargeAdjustSteps(t *testing.T) {
	s, clk := syncedSession(t, "B", ms)
	s.adjustLocked(clk.now, 200*ms, ms)
	if got := offsetAt(s, clk); got != 200*ms {
		t.Fatalf("offset = %v, want 200ms at once", got)
	}
}

func TestSmallAdjustSlews(t *testing.T) {
	s, clk := syncedSession(t, "B", ms)
	s.adjustLocked(clk.now, 50*ms, ms)

	steps := []struct {
		after time.Duration
		want  time.Duration
	}{
		{0, 0},
		{500 * ms, 25 * ms}, // 5% of 500 ms
		{time.Second, 50 * ms},
		{5 * time.Second, 50 * ms}, // never past the correction
	}
	start := clk.now
	for _, st := range steps {
		clk.now = start + st.after
		if got := offsetAt(s, clk); got != st.want {
			t.Fatalf("after %v offset = %v, want %v", st.after, got, st.want)
		}
	}
}

func TestNegativeSlewKeepsGroupTimeMonotonic(t *testing.T) {
	s, clk := syncedSession(t, "B", ms)
	s.adjustLocked(clk.now, -80*ms, ms)

	prev, _ := s.GroupNow()
	for i := 0; i < 40; i++ {
		clk.now += 50 * ms
		now, _ := s.GroupNow()
		if now < prev {
			t.Fatalf("group time went back from %v to %v", prev, now)
		}
		prev = now
	}
	if got := offsetAt(s, clk); got != -80*ms {
		t.Fatalf("offset after 2s = %v, want -80ms", got)
	}
}

func TestNewAdjustReplacesRestOfSlew(t *testing.T) {
	s, clk := syncedSession(t, "B", ms)
	s.adjustLocked(clk.now, 40*ms, ms)
	clk.now += 400 * ms // 20 ms of the 40 applied
	s.adjustLocked(clk.now, 10*ms, ms)
	clk.now += time.Second
	if got := offsetAt(s, clk); got != 30*ms {
		t.Fatalf("offset = %v, want 20ms kept + 10ms new = 30ms", got)
	}
}

// --- error bound and status ---

func TestBoundUnsyncedUntilFirstAdjust(t *testing.T) {
	s, clk, _ := newTestSession(t, "B")
	if got := s.boundLocked(clk.now); got != unsynced {
		t.Fatalf("bound = %v, want unsynced", got)
	}
}

func TestBoundGrowsWithDriftAndSlew(t *testing.T) {
	s, clk := syncedSession(t, "B", 2*ms)
	clk.now += 10 * time.Second
	// 2 ms + 400 ppm × 10 s
	if got := s.boundLocked(clk.now); got != 6*ms {
		t.Fatalf("bound after 10s = %v, want 6ms", got)
	}

	s.adjustLocked(clk.now, 20*ms, 2*ms)
	// the unslewed 20 ms counts too
	if got := s.boundLocked(clk.now); got != 22*ms {
		t.Fatalf("bound while slewing = %v, want 22ms", got)
	}
}

func TestStatusMember(t *testing.T) {
	s, clk, _ := newTestSession(t, "B")
	s.lastHeard = clk.now
	if got := s.statusLocked(clk.now); got != RESYNCING {
		t.Fatalf("before sync = %v, want RESYNCING", got)
	}

	s.adjustLocked(clk.now, 0, 2*ms)
	start := clk.now
	cases := []struct {
		silent time.Duration
		want   Status
	}{
		{0, SYNCED},
		{900 * ms, SYNCED},
		{1500 * ms, RESYNCING},          // past leaderTimeout
		{4 * time.Second, DISCONNECTED}, // past lostTimeout
	}
	for _, c := range cases {
		clk.now = start + c.silent
		if got := s.statusLocked(clk.now); got != c.want {
			t.Fatalf("leader silent %v: status = %v, want %v", c.silent, got, c.want)
		}
	}
}

func TestStatusLargeBoundResyncing(t *testing.T) {
	s, clk := syncedSession(t, "B", 30*ms)
	if got := s.statusLocked(clk.now); got != RESYNCING {
		t.Fatalf("bound 30ms: status = %v, want RESYNCING", got)
	}
}

func TestStatusLeaderIgnoresSilence(t *testing.T) {
	s, clk := syncedSession(t, "A", ms)
	clk.now += 5 * time.Second
	if got := s.statusLocked(clk.now); got != SYNCED {
		t.Fatalf("leader status = %v, want SYNCED", got)
	}
}

// --- Position ---

func TestPositionPlaying(t *testing.T) {
	s, clk := syncedSession(t, "B", 4*ms)
	s.state = PlaybackState{Epoch: 1, Playing: true, AnchorPos: 5 * time.Second, AnchorTime: clk.now, Rate: 2}
	clk.now += time.Second

	pos, unc, st := s.Position()
	if pos != 7*time.Second {
		t.Fatalf("pos = %v, want 7s", pos)
	}
	// bound (4 ms + 0.4 ms drift) × rate 2
	if unc != 8800*time.Microsecond {
		t.Fatalf("uncertainty = %v, want 8.8ms", unc)
	}
	if st != SYNCED {
		t.Fatalf("status = %v, want SYNCED", st)
	}
}

func TestPositionPausedHasNoUncertainty(t *testing.T) {
	s, clk := syncedSession(t, "B", 4*ms)
	s.state = PlaybackState{Epoch: 1, Playing: false, AnchorPos: 5 * time.Second, AnchorTime: clk.now, Rate: 1}
	clk.now += time.Second

	pos, unc, _ := s.Position()
	if pos != 5*time.Second || unc != 0 {
		t.Fatalf("pos=%v unc=%v, want 5s and 0", pos, unc)
	}
}

// --- Members ---

func TestMembersLeaderView(t *testing.T) {
	s, clk := syncedSession(t, "A", ms)
	s.lastAck["B"] = clk.now - time.Second
	s.reported["B"] = SYNCED
	s.lastAck["C"] = clk.now - 4*time.Second // too long ago
	s.reported["C"] = SYNCED

	got := s.Members()
	want := map[string]Status{"A": SYNCED, "B": SYNCED, "C": DISCONNECTED}
	assertStatuses(t, got, want)

	// ACKed recently but never said its status
	s.lastAck["C"] = clk.now
	delete(s.reported, "C")
	if st := s.Members()["C"]; st != RESYNCING {
		t.Fatalf("C = %v, want RESYNCING", st)
	}
}

func TestMembersUsesLeaderViewWithOwnStatus(t *testing.T) {
	s, _ := syncedSession(t, "B", ms)
	// the leader last saw B as RESYNCING; B's own status wins
	s.peerStatus = map[string]Status{"A": SYNCED, "B": RESYNCING, "C": RESYNCING}

	assertStatuses(t, s.Members(), map[string]Status{"A": SYNCED, "B": SYNCED, "C": RESYNCING})
}

func TestMembersWithoutLeaderView(t *testing.T) {
	s, _ := syncedSession(t, "B", ms)
	assertStatuses(t, s.Members(), map[string]Status{"A": DISCONNECTED, "B": SYNCED, "C": DISCONNECTED})
}

func TestMembersWhenDisconnected(t *testing.T) {
	s, clk := syncedSession(t, "B", ms)
	s.peerStatus = map[string]Status{"A": SYNCED, "B": SYNCED, "C": SYNCED}
	clk.now += 4 * time.Second // B lost the leader, so its view is stale

	assertStatuses(t, s.Members(), map[string]Status{"A": DISCONNECTED, "B": DISCONNECTED, "C": DISCONNECTED})
}

func assertStatuses(t *testing.T, got, want map[string]Status) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("Members() = %v, want %v", got, want)
	}
	for id, st := range want {
		if got[id] != st {
			t.Fatalf("Members() = %v, want %v", got, want)
		}
	}
}

// A member that just restarted has a raw clock, which must not move the
// group once it has formed. It still gets an adjustment onto group time.
func TestFinishRoundIgnoresUnsyncedOnceFormed(t *testing.T) {
	s, _ := syncedSession(t, "A", ms)
	s.formed = true
	s.readings = map[string]clockReading{
		"B": {diff: 2 * ms, half: ms, synced: true},
		"C": {diff: 3 * time.Second, half: ms},
	}
	adjusts := s.finishRoundLocked()
	if got := adjusts["B"].Adjust; got != -ms { // avg of 0 and 2 ms is 1 ms
		t.Errorf("B adjust = %v, want %v", got, -ms)
	}
	if got, want := adjusts["C"].Adjust, ms-3*time.Second; got != want {
		t.Errorf("C adjust = %v, want %v", got, want)
	}
}

// While the group is forming nobody is synced yet, so everyone counts.
func TestFinishRoundCountsUnsyncedWhileForming(t *testing.T) {
	s, _ := syncedSession(t, "A", ms)
	s.readings = map[string]clockReading{"B": {diff: 4 * ms, half: ms}}
	if got := s.finishRoundLocked()["B"].Adjust; got != -2*ms {
		t.Errorf("B adjust = %v, want %v", got, -2*ms)
	}
	if !s.formed {
		t.Error("formed = false after a round that averaged in B")
	}
}

// A clock can read earlier than slewFrom, e.g. one that starts negative
// before its first sync. No slew has been applied then, not a negative one.
func TestSlewedBeforeSlewFrom(t *testing.T) {
	s := &session{}
	if got := s.slewedLocked(-400 * time.Millisecond); got != 0 {
		t.Errorf("slewed = %v at local time -400ms, want 0", got)
	}
}
