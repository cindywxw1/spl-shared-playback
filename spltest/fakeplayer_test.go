package spltest

import (
	"testing"
	"time"
)

// timed runs f and returns the true-time window it ran in.
func timed(t *testing.T, f func() error) span {
	t.Helper()
	lo := TrueNow()
	if err := f(); err != nil {
		t.Fatal(err)
	}
	return span{lo, TrueNow()}
}

// readPlayer returns p's position and the true-time window of the read.
func readPlayer(t *testing.T, p *FakePlayer) (time.Duration, span) {
	t.Helper()
	lo := TrueNow()
	pos, err := p.Position()
	if err != nil {
		t.Fatal(err)
	}
	return pos, span{lo, TrueNow()}
}

// checkAdvanced checks that pos = from + true time since the call in
// window since, × rate, given the read happened in window read.
func checkAdvanced(t *testing.T, pos, from time.Duration, rate float64, since, read span) {
	t.Helper()
	lo := from + time.Duration(float64(read.lo-since.hi)*rate)
	hi := from + time.Duration(float64(read.hi-since.lo)*rate)
	if pos < lo || pos > hi {
		t.Fatalf("position %v, want in [%v, %v]", pos, lo, hi)
	}
}

func TestFakePlayerStartsPausedAtZero(t *testing.T) {
	p := NewFakePlayer()
	time.Sleep(20 * time.Millisecond)
	if pos, _ := readPlayer(t, p); pos != 0 {
		t.Fatalf("position = %v, want 0 while paused", pos)
	}
}

func TestFakePlayerPlayAdvances(t *testing.T) {
	p := NewFakePlayer()
	started := timed(t, func() error { return p.SetPaused(false) })
	time.Sleep(30 * time.Millisecond)
	pos, read := readPlayer(t, p)
	checkAdvanced(t, pos, 0, 1, started, read)
}

func TestFakePlayerPauseFreezes(t *testing.T) {
	p := NewFakePlayer()
	p.SetPaused(false)
	time.Sleep(20 * time.Millisecond)
	p.SetPaused(true)
	frozen, _ := readPlayer(t, p)
	time.Sleep(20 * time.Millisecond)
	if pos, _ := readPlayer(t, p); pos != frozen || pos == 0 {
		t.Fatalf("position moved while paused: %v then %v", frozen, pos)
	}
}

func TestFakePlayerSeekWhilePaused(t *testing.T) {
	p := NewFakePlayer()
	p.Seek(5 * time.Second)
	time.Sleep(10 * time.Millisecond)
	if pos, _ := readPlayer(t, p); pos != 5*time.Second {
		t.Fatalf("position = %v, want 5s", pos)
	}
}

func TestFakePlayerSeekWhilePlaying(t *testing.T) {
	p := NewFakePlayer()
	p.SetPaused(false)
	time.Sleep(10 * time.Millisecond)
	sought := timed(t, func() error { return p.Seek(5 * time.Second) })
	time.Sleep(20 * time.Millisecond)
	pos, read := readPlayer(t, p)
	checkAdvanced(t, pos, 5*time.Second, 1, sought, read) // keeps playing from 5 s
}

func TestFakePlayerSetSpeed(t *testing.T) {
	p := NewFakePlayer()
	p.Seek(time.Second)
	p.SetPaused(false)
	time.Sleep(10 * time.Millisecond)

	before, first := readPlayer(t, p)
	changed := timed(t, func() error { return p.SetSpeed(2) })
	time.Sleep(30 * time.Millisecond)
	pos, read := readPlayer(t, p)

	// at least: 2x for all the time after SetSpeed returned;
	// at most: 2x for all the time since the first read began
	lo := before + time.Duration(float64(read.lo-changed.hi)*2)
	hi := before + time.Duration(float64(read.hi-first.lo)*2)
	if pos < lo || pos > hi {
		t.Fatalf("position at 2x = %v, want in [%v, %v]", pos, lo, hi)
	}
}

func TestFakePlayerSpeedWhilePausedAppliesOnPlay(t *testing.T) {
	p := NewFakePlayer()
	p.SetSpeed(2)
	if pos, _ := readPlayer(t, p); pos != 0 {
		t.Fatalf("SetSpeed moved a paused player to %v", pos)
	}
	started := timed(t, func() error { return p.SetPaused(false) })
	time.Sleep(30 * time.Millisecond)
	pos, read := readPlayer(t, p)
	checkAdvanced(t, pos, 0, 2, started, read)
}
