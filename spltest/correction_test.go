package spltest

import (
	"testing"
	"time"

	"p3/spl"
)

// End to end test
// Correction loop end to end (P1): drifting players are pulled back to the
// group position, and a player that jumps ahead is sought back.

// worstGap returns the largest |player - target| over SAMPLE events after
// from where the member is SYNCED and playing, and which member it was.
func worstGap(l *Log, from time.Duration) (time.Duration, string) {
	var worst time.Duration
	var who string
	for _, e := range l.Events() {
		if e.Kind != SAMPLE || e.True < from || e.Status != spl.SYNCED || !e.State.Playing {
			continue
		}
		gap := e.PlayerPos - e.TargetPos
		if gap < 0 {
			gap = -gap
		}
		if gap > worst {
			worst, who = gap, e.Member
		}
	}
	return worst, who
}

// play starts the group playing and waits for every player to apply it.
func play(t *testing.T, h *Harness) {
	t.Helper()
	h.WaitReady()
	id, err := h.Leader().Session.Play()
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	if err := h.Leader().Session.WaitConfirmed(id, 2*time.Second); err != nil {
		t.Fatalf("WaitConfirmed: %v", err)
	}
}

// Players running 1% fast or slow would drift 10 ms every second; the
// correction loop must keep them within 50 ms of the target.
func TestCorrectionFixesPlayerDrift(t *testing.T) {
	h := NewHarness(t, Options{
		N:       3,
		Offsets: []time.Duration{0, 40 * time.Millisecond, -30 * time.Millisecond},
		Drifts:  []float64{0, 200e-6, -200e-6},
	})
	h.Member("m1").Player.SetDrift(0.01)
	h.Member("m2").Player.SetDrift(-0.01)
	play(t, h)

	start := TrueNow()
	time.Sleep(6 * time.Second) // uncorrected, m1 and m2 would end 120 ms apart
	if worst, who := worstGap(h.Log, start); worst > 50*time.Millisecond {
		t.Errorf("%s was %v off target, max 50ms", who, worst)
	}
	if err := CheckP1(h.Log); err != nil {
		t.Error(err)
	}
	if err := CheckP2(h.Log); err != nil {
		t.Error(err)
	}
}

// A player knocked 2 s off target is sought back within about a second.
func TestCorrectionSeeksBack(t *testing.T) {
	h := NewHarness(t, Options{N: 3})
	play(t, h)
	time.Sleep(time.Second)

	p := h.Member("m2").Player
	pos, _ := p.Position()
	p.Seek(pos + 2*time.Second) // as if someone dragged mpv's seek bar

	back := Eventually(2*time.Second, func() bool {
		pos, _ := p.Position()
		target, _, _ := h.Member("m2").Session.Position()
		gap := pos - target
		return gap < 50*time.Millisecond && gap > -50*time.Millisecond
	})
	if !back {
		t.Fatal("m2 not back within 50 ms of target after 2 s")
	}
}
