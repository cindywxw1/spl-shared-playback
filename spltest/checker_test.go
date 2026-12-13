package spltest

import (
	"testing"
	"time"

	"p3/spl"
)

// Checkers themselves: CheckP1–P5 catch hand-built violations and pass
// correct logs, including around seeks, crashes and jitter.

// ms is shorthand for building logs by hand.
func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

// logOf builds a Log from hand-written events.
func logOf(evs ...Event) *Log {
	l := NewLog()
	for _, e := range evs {
		l.Record(e)
	}
	return l
}

// ev is a SAMPLE event for member at true time t holding version seq.
func ev(t time.Duration, member string, seq uint64, st spl.Status) Event {
	return Event{True: t, Member: member, Kind: SAMPLE, Status: st, State: spl.PlaybackState{Seq: seq}}
}

func TestCheckP5(t *testing.T) {
	// A player call tagged with a newer version than a later sample is
	// not a rollback; P5 ignores calls.
	callAhead := logOf(
		call(ms(0), "m0", 2),
		ev(ms(1), "m0", 1, spl.SYNCED),
	)
	if err := CheckP5(callAhead); err != nil {
		t.Fatalf("call ahead of sample: %v", err)
	}

	good := logOf(
		ev(ms(0), "m0", 1, spl.SYNCED),
		ev(ms(10), "m1", 0, spl.SYNCED), // other members may lag
		ev(ms(20), "m0", 2, spl.SYNCED),
		ev(ms(30), "m0", 2, spl.SYNCED),
	)
	if err := CheckP5(good); err != nil {
		t.Fatalf("good log: %v", err)
	}
	bad := logOf(
		ev(ms(0), "m0", 2, spl.SYNCED),
		ev(ms(10), "m0", 1, spl.SYNCED),
	)
	if CheckP5(bad) == nil {
		t.Fatal("bad log: P5 violation not caught")
	}
}

// call is a CALL_SEEK event for member at true time t tagged with version seq.
func call(t time.Duration, member string, seq uint64) Event {
	return Event{True: t, Member: member, Kind: CALL_SEEK, State: spl.PlaybackState{Seq: seq}}
}

func TestCheckP2(t *testing.T) {
	synced := []Event{ev(0, "m0", 0, spl.SYNCED), ev(0, "m1", 0, spl.SYNCED), ev(0, "m2", 0, spl.SYNCED)}

	// All three apply version 1 within 30 ms; m0's later calls don't count.
	good := logOf(append(synced,
		call(ms(100), "m0", 1),
		call(ms(120), "m1", 1),
		call(ms(130), "m2", 1),
		call(ms(400), "m0", 1),
	)...)
	if err := CheckP2(good); err != nil {
		t.Fatalf("good log: %v", err)
	}

	// m2 applies version 1 80 ms after m0.
	bad := logOf(append(synced,
		call(ms(100), "m0", 1),
		call(ms(110), "m1", 1),
		call(ms(180), "m2", 1),
	)...)
	if CheckP2(bad) == nil {
		t.Fatal("bad log: P2 violation not caught")
	}

	// m2 was cut off when the group applied version 1, so applying it
	// 2 s late on rejoin is fine.
	rejoin := logOf(
		ev(0, "m0", 0, spl.SYNCED),
		ev(0, "m1", 0, spl.SYNCED),
		ev(0, "m2", 0, spl.DISCONNECTED),
		call(ms(100), "m0", 1),
		call(ms(110), "m1", 1),
		call(ms(2100), "m2", 1),
	)
	if err := CheckP2(rejoin); err != nil {
		t.Fatalf("rejoin log: %v", err)
	}
}

func TestCheckP4(t *testing.T) {
	// m1 catches up 1.5 s after m0 gets version 1: fine.
	good := logOf(
		ev(ms(0), "m0", 0, spl.SYNCED),
		ev(ms(0), "m1", 0, spl.SYNCED),
		ev(ms(100), "m0", 1, spl.SYNCED),
		ev(ms(1600), "m1", 1, spl.SYNCED),
		ev(ms(3000), "m1", 1, spl.SYNCED),
	)
	if err := CheckP4(good); err != nil {
		t.Fatalf("good log: %v", err)
	}

	// m1 stays SYNCED on version 0 for 2.5 s after version 1 exists.
	bad := logOf(
		ev(ms(0), "m0", 0, spl.SYNCED),
		ev(ms(0), "m1", 0, spl.SYNCED),
		ev(ms(100), "m0", 1, spl.SYNCED),
		ev(ms(2600), "m1", 0, spl.SYNCED),
	)
	if CheckP4(bad) == nil {
		t.Fatal("bad log: P4 violation not caught")
	}

	// Same lag, but m1 is cut off (not SYNCED): not a violation.
	cut := logOf(
		ev(ms(0), "m0", 0, spl.SYNCED),
		ev(ms(0), "m1", 0, spl.SYNCED),
		ev(ms(100), "m0", 1, spl.SYNCED),
		ev(ms(1000), "m1", 0, spl.RESYNCING),
		ev(ms(2600), "m1", 0, spl.DISCONNECTED),
	)
	if err := CheckP4(cut); err != nil {
		t.Fatalf("cut-off member: %v", err)
	}
}

// playing is a SYNCED, playing SAMPLE for member at true time t on version 1,
// with its player at pos. GroupTime and AnchorTime are both 0, so the
// version doesn't count as late.
func playing(t time.Duration, member string, pos time.Duration) Event {
	return Event{True: t, Member: member, Kind: SAMPLE, Status: spl.SYNCED, PlayerPos: pos,
		State: spl.PlaybackState{Seq: 1, Playing: true, Rate: 1}}
}

func TestCheckP1(t *testing.T) {
	// two members playing in step, sampled every 500 ms for 4 s, with
	// m1's offset from m0 at each sample given by off(t)
	run := func(off func(t time.Duration) time.Duration, tweak func(e *Event)) *Log {
		var evs []Event
		for t := ms(0); t <= ms(4000); t += ms(500) {
			a, b := playing(t, "m0", t), playing(t, "m1", t+off(t))
			if tweak != nil {
				tweak(&b)
			}
			evs = append(evs, a, b)
		}
		return logOf(evs...)
	}
	const late = 3 * time.Second // when the "bad" offset starts
	off80 := func(t time.Duration) time.Duration {
		if t >= late {
			return ms(80)
		}
		return ms(20)
	}

	if err := CheckP1(run(func(time.Duration) time.Duration { return ms(30) }, nil)); err != nil {
		t.Errorf("30 ms apart: %v", err)
	}
	if CheckP1(run(off80, nil)) == nil {
		t.Error("80 ms apart: P1 violation not caught")
	}
	// m1 is 80 ms off but paused, on another version, or not SYNCED: skipped
	skips := map[string]func(e *Event){
		"paused":        func(e *Event) { e.State.Playing = false },
		"other version": func(e *Event) { e.State.Seq = 2 },
		"not SYNCED":    func(e *Event) { e.Status = spl.RESYNCING },
	}
	for name, tweak := range skips {
		if err := CheckP1(run(off80, tweak)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	// m1 rejoins (becomes SYNCED) at 2.5 s and is 80 ms off at 3–4 s: inside
	// the 2 s grace, so fine. Still off at 4.5 s, 2 s after: caught.
	rejoin := func(e *Event) {
		if e.True < ms(2500) {
			e.Status = spl.RESYNCING
		}
	}
	if err := CheckP1(run(off80, rejoin)); err != nil {
		t.Errorf("80 ms off within 2 s of rejoining: %v", err)
	}
	longer := run(off80, rejoin)
	longer.Record(playing(ms(4500), "m0", ms(4500)))
	longer.Record(playing(ms(4500), "m1", ms(4580)))
	if CheckP1(longer) == nil {
		t.Error("80 ms off 2 s after rejoining: P1 violation not caught")
	}

	// m1 gets version 2 late (its first sample is past the anchor time)
	// at 3 s and is 80 ms off right after; m0 is on version 2 too.
	lateUpdate := logOf(
		playing(ms(2500), "m0", ms(2500)), playing(ms(2500), "m1", ms(2500)),
		playing(ms(3000), "m0", ms(3000)), playing(ms(3000), "m1", ms(3080)),
	)
	evs := lateUpdate.Events()
	for i := range evs {
		if evs[i].True >= ms(3000) {
			evs[i].State.Seq = 2
			evs[i].State.AnchorTime = ms(2900)
			evs[i].GroupTime = ms(3000)
		}
	}
	early := []Event{playing(0, "m0", 0), playing(0, "m1", 0)}
	if err := CheckP1(logOf(append(early, evs...)...)); err != nil {
		t.Errorf("80 ms off right after a late update: %v", err)
	}

	// samples 10 ms apart: m1's earlier one is moved forward 10 ms first
	apart := logOf(
		playing(0, "m0", 0), playing(0, "m1", 0),
		playing(ms(2500), "m1", ms(2500)),
		playing(ms(2510), "m0", ms(2510)),
	)
	if err := CheckP1(apart); err != nil {
		t.Errorf("in step, sampled 10 ms apart: %v", err)
	}
}

// TestChecksOnRealRun runs a group with skewed, drifting clocks through a few
// commands and checks P2, P4 and P5 on the resulting log.
func TestChecksOnRealRun(t *testing.T) {
	h := NewHarness(t, Options{
		N:       3,
		Offsets: []time.Duration{0, 40 * time.Millisecond, -30 * time.Millisecond},
		Drifts:  []float64{0, 200e-6, -200e-6},
	})
	h.WaitReady() // leader needs acks from a rebroadcast before it accepts commands
	if !Eventually(5*time.Second, func() bool { return allSynced(h) }) {
		t.Fatal("group never became SYNCED")
	}
	s := h.Leader().Session
	if _, err := s.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := h.Member("m1").Session.Seek(10 * time.Second); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := s.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	time.Sleep(2500 * time.Millisecond)

	if err := CheckP1(h.Log); err != nil {
		t.Error(err)
	}
	if err := CheckP2(h.Log); err != nil {
		t.Error(err)
	}
	if err := CheckP5(h.Log); err != nil {
		t.Error(err)
	}
	if err := CheckP4(h.Log); err != nil {
		t.Error(err)
	}
	if err := CheckP3(h.Log); err != nil {
		t.Error(err)
	}
}

// m1 jumps to a seek 10 ms after m0 does. That is P2's business, so P1
// allows it, but not a member that still hasn't jumped 60 ms after.
func TestCheckP1AroundSeek(t *testing.T) {
	const seekAt = 3 * time.Second
	run := func(m1Jump time.Duration) *Log {
		var evs []Event
		for tm := ms(0); tm <= ms(4000); tm += ms(10) {
			for m, jump := range map[string]time.Duration{"m0": seekAt, "m1": m1Jump} {
				pos := tm
				if tm >= jump {
					pos += 30 * time.Second
				}
				e := playing(tm, m, pos)
				e.GroupTime = tm
				if tm >= seekAt-ms(100) { // scheduled 100 ms ahead
					e.State.Seq = 2
					e.State.AnchorTime = seekAt
				}
				evs = append(evs, e)
			}
		}
		return logOf(evs...)
	}
	if err := CheckP1(run(seekAt + ms(10))); err != nil {
		t.Errorf("jumped 10 ms apart: %v", err)
	}
	if CheckP1(run(seekAt+ms(60))) == nil {
		t.Error("60 ms after the seek and not there yet: P1 violation not caught")
	}
}

// A restarted member comes back at version 0: allowed after a CRASH event,
// a P5 violation without one.
func TestCheckP5Crash(t *testing.T) {
	before, after := ev(ms(0), "m1", 3, spl.SYNCED), ev(ms(100), "m1", 0, spl.RESYNCING)
	if err := CheckP5(logOf(before, Event{True: ms(50), Member: "m1", Kind: CRASH}, after)); err != nil {
		t.Errorf("restart: %v", err)
	}
	if CheckP5(logOf(before, after)) == nil {
		t.Error("no crash: P5 violation not caught")
	}
}

// clockAt is a SAMPLE for member at true time t whose group clock is off
// from true time by off, with reported bound unc.
func clockAt(t time.Duration, member string, off, unc time.Duration) Event {
	return Event{True: t, Member: member, Kind: SAMPLE, GroupTime: t + off, Uncertainty: unc}
}

func TestCheckP3(t *testing.T) {
	// 10 ms apart with bounds 6 + 6: fine
	good := logOf(clockAt(ms(0), "m0", 0, ms(6)), clockAt(ms(1), "m1", ms(10), ms(6)))
	if err := CheckP3(good); err != nil {
		t.Errorf("within bounds: %v", err)
	}
	// 15 ms apart with bounds 5 + 5 (+2 slack): one of them is wrong
	bad := logOf(clockAt(ms(0), "m0", 0, ms(5)), clockAt(ms(1), "m1", ms(15), ms(5)))
	if CheckP3(bad) == nil {
		t.Error("15 ms apart, bounds 5 + 5: P3 violation not caught")
	}
	// the same gap, but samples too far apart in time to compare
	apart := logOf(clockAt(ms(0), "m0", 0, ms(5)), clockAt(ms(100), "m1", ms(15), ms(5)))
	if err := CheckP3(apart); err != nil {
		t.Errorf("samples 100 ms apart: %v", err)
	}
	// m1's last sample is from before it crashed, so m0 is not compared with it
	crash := logOf(clockAt(ms(0), "m1", ms(15), ms(5)), Event{True: ms(1), Member: "m1", Kind: CRASH},
		clockAt(ms(2), "m0", 0, ms(5)))
	if err := CheckP3(crash); err != nil {
		t.Errorf("after a crash: %v", err)
	}
}

// TestCheckP3UnderJitter: with 2-20 ms of random delay, a clock reading can
// be off by up to rtt/2, so members' group clocks really do disagree. Each
// must still be within the bound it reports.
func TestCheckP3UnderJitter(t *testing.T) {
	h := NewHarness(t, Options{
		N:       3,
		Offsets: []time.Duration{0, 40 * time.Millisecond, -30 * time.Millisecond},
		Drifts:  []float64{0, 200e-6, -200e-6},
	})
	h.Net.SetDelay(2*time.Millisecond, 20*time.Millisecond)
	time.Sleep(6 * time.Second) // three clock sync rounds
	if err := CheckP3(h.Log); err != nil {
		t.Error(err)
	}
}
