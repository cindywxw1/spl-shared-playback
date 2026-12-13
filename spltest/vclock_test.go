package spltest

import (
	"testing"
	"time"
)

// These tests run on real time, so instead of fixed tolerances they read
// TrueNow() just before and just after each call and check that the result
// lies inside the range those two readings allow.

// span is a true-time window [lo, hi] that one call happened inside.
type span struct{ lo, hi time.Duration }

// readClock calls c.Now() and returns its value with the true-time window.
func readClock(c *VClock) (time.Duration, span) {
	lo := TrueNow()
	t := c.Now()
	return t, span{lo, TrueNow()}
}

// scaled returns d × (1 + drift).
func scaled(d time.Duration, drift float64) time.Duration {
	return time.Duration(float64(d) * (1 + drift))
}

func TestVClockStartsAtOffset(t *testing.T) {
	before := TrueNow()
	c := NewVClock(40*time.Millisecond, 0)
	now, s := readClock(c)
	if now < 40*time.Millisecond || now > 40*time.Millisecond+(s.hi-before) {
		t.Fatalf("Now() = %v right after start, want 40ms + at most %v", now, s.hi-before)
	}
}

func TestVClockNegativeOffset(t *testing.T) {
	c := NewVClock(-30*time.Millisecond, 0)
	if now := c.Now(); now >= 0 {
		t.Fatalf("Now() = %v, want below 0", now)
	}
}

func TestVClockDrift(t *testing.T) {
	for _, drift := range []float64{0, 0.5, -0.5, 200e-6} {
		c := NewVClock(0, drift)
		n0, s0 := readClock(c)
		time.Sleep(50 * time.Millisecond)
		n1, s1 := readClock(c)

		// local elapsed = true elapsed × (1 + drift), and true elapsed is
		// between the inner and outer edges of the two windows
		got := n1 - n0
		lo, hi := scaled(s1.lo-s0.hi, drift), scaled(s1.hi-s0.lo, drift)
		if got < lo-time.Microsecond || got > hi+time.Microsecond {
			t.Fatalf("drift %v: local elapsed %v, want in [%v, %v]", drift, got, lo, hi)
		}
	}
}

func TestVClockAfterWaitsLocalTime(t *testing.T) {
	for _, drift := range []float64{0, 1.0, -0.5} {
		c := NewVClock(0, drift)
		const d = 100 * time.Millisecond
		start := c.Now()
		trueStart := TrueNow()
		<-c.After(d)
		trueTook := TrueNow() - trueStart

		if local := c.Now() - start; local < d-time.Microsecond {
			t.Fatalf("drift %v: fired after %v of local time, want at least %v", drift, local, d)
		}
		// a fast clock reaches d sooner in true time, a slow one later
		if want := time.Duration(float64(d) / (1 + drift)); trueTook < want-time.Millisecond {
			t.Fatalf("drift %v: fired after %v true, want at least %v", drift, trueTook, want)
		}
	}
}

func TestVClockFastFiresBeforeTrueTime(t *testing.T) {
	c := NewVClock(0, 1.0) // runs twice as fast
	start := TrueNow()
	<-c.After(200 * time.Millisecond)
	if took := TrueNow() - start; took >= 200*time.Millisecond {
		t.Fatalf("2x clock: After(200ms) took %v true, want about 100ms", took)
	}
}
