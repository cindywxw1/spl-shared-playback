package spl

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// Unit Tests
// Correction loop unit tests: seek on large gaps, speed nudge on small ones,
// wait after a seek, and no correction while not SYNCED (supports P1).

// stubPlayer reports a fixed position and records every call.
type stubPlayer struct {
	pos   time.Duration
	calls []string
}

func (p *stubPlayer) Position() (time.Duration, error) { return p.pos, nil }
func (p *stubPlayer) SetPaused(b bool) error {
	p.calls = append(p.calls, fmt.Sprintf("paused %v", b))
	return nil
}
func (p *stubPlayer) Seek(pos time.Duration) error {
	p.calls = append(p.calls, fmt.Sprintf("seek %v", pos))
	return nil
}
func (p *stubPlayer) SetSpeed(r float64) error {
	p.calls = append(p.calls, fmt.Sprintf("speed %.3f", r))
	return nil
}

func TestCorrectOnce(t *testing.T) {
	// group time is 10s (stub clock, offset 0); playing from 0 at time 0
	// means the target is 10s
	playing := PlaybackState{Epoch: 1, Seq: 1, Playing: true, Rate: 1}
	paused := PlaybackState{Epoch: 1, Seq: 1, AnchorPos: 10 * time.Second, Rate: 1}
	later := playing
	later.AnchorTime = 11 * time.Second // not due yet

	cases := []struct {
		name  string
		st    PlaybackState
		pos   time.Duration
		speed float64 // speed the player was last given
		want  []string
	}{
		{"in sync", playing, 10 * time.Second, 1, nil},
		{"far behind seeks", playing, 9500 * ms, 1, []string{"seek 10s", "paused false"}},
		{"far ahead seeks", playing, 10500 * ms, 1, []string{"seek 10s", "paused false"}},
		{"slightly behind speeds up", playing, 9970 * ms, 1, []string{"speed 1.030"}},
		{"slightly ahead slows down", playing, 10030 * ms, 1, []string{"speed 0.970"}},
		{"nudge is capped", playing, 9850 * ms, 1, []string{"speed 1.050"}},
		{"same nudge not resent", playing, 9970 * ms, 1.03, nil},
		{"back in sync restores speed", playing, 9995 * ms, 1.03, []string{"speed 1.000"}},
		{"paused small gap ignored", paused, 9950 * ms, 1, nil},
		{"paused big gap seeks", paused, 9 * time.Second, 1, []string{"seek 10s", "paused true"}},
		{"command not due yet", later, 5 * time.Second, 1, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := syncedSession(t, "B", 5*ms)
			p := &stubPlayer{pos: c.pos}
			s.player = p
			s.state = c.st
			s.playerSpeed = c.speed
			s.correctOnce()
			if !reflect.DeepEqual(p.calls, c.want) {
				t.Errorf("calls = %v, want %v", p.calls, c.want)
			}
		})
	}
}

func TestCorrectWaitsAfterSeek(t *testing.T) {
	s, clk := syncedSession(t, "B", 5*ms)
	p := &stubPlayer{pos: 9 * time.Second}
	s.player = p
	s.state = PlaybackState{Epoch: 1, Seq: 1, Playing: true, Rate: 1}

	s.correctOnce() // seeks; the stub player doesn't move, like mpv mid-seek
	clk.now += seekSettle / 2
	s.correctOnce() // still settling: nothing
	if len(p.calls) != 2 {
		t.Fatalf("calls = %v, want one seek", p.calls)
	}
	clk.now += seekSettle
	s.correctOnce() // settled and still behind: seeks again
	if len(p.calls) != 4 {
		t.Fatalf("calls = %v, want two seeks", p.calls)
	}
}

func TestCorrectSkipsUnsynced(t *testing.T) {
	s, _, _ := newTestSession(t, "B") // never synced
	p := &stubPlayer{}
	s.player = p
	s.state = PlaybackState{Epoch: 1, Seq: 1, Playing: true, Rate: 1}
	s.correctOnce()
	if len(p.calls) != 0 {
		t.Errorf("calls = %v, want none", p.calls)
	}
}
