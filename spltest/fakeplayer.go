package spltest

// Fake player: a Player with optional drift that logs every call SPL
// makes, so tests can check real player positions.

import (
	"sync"
	"time"

	"p3/spl"
)

var _ spl.Player = (*FakePlayer)(nil)

// FakePlayer stands in for mpv. Its position advances with true time
// while it is playing.
type FakePlayer struct {
	mu         sync.Mutex
	paused     bool
	rate       float64
	anchorPos  time.Duration
	anchorTrue time.Duration
	drift      float64 // runs this much fast(+) or slow(-) (e.g. +0.01 = 1%)
	// logging (off until SetLog)
	log    *Log
	member string
	state  func() spl.PlaybackState
}

// NewFakePlayer makes a paused player at position 0.
func NewFakePlayer() *FakePlayer {
	p := &FakePlayer{
		paused:     true,
		rate:       1.0,
		anchorTrue: TrueNow(),
	}
	return p
}

// SetLog makes the player record every call in l as member. state reports
// the member's playback state, so each call is tagged with the version
// being applied. Without SetLog the player logs nothing.
func (p *FakePlayer) SetLog(l *Log, member string, state func() spl.PlaybackState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log, p.member, p.state = l, member, state
}

// record logs one player call with the position right after it.
func (p *FakePlayer) record(kind eventKind) {
	p.mu.Lock()
	l, member, state := p.log, p.member, p.state
	e := Event{True: TrueNow(), Member: member, Kind: kind, PlayerPos: p.pos()}
	p.mu.Unlock()
	if l == nil {
		return
	}
	if state != nil {
		e.State = state() // called without p.mu, so no lock-order problem
	}
	l.Record(e)
}

func (p *FakePlayer) pos() time.Duration {
	if p.paused {
		return p.anchorPos
	} else {
		return p.anchorPos + time.Duration(float64(TrueNow()-p.anchorTrue)*p.rate*(1+p.drift))
	}
}

// Position returns where this player's video currently is.
func (p *FakePlayer) Position() (time.Duration, error) {
	p.mu.Lock()
	pos := p.pos()
	p.mu.Unlock()
	return pos, nil
}

// SetPaused pauses or resumes this player.
func (p *FakePlayer) SetPaused(paused bool) error {
	p.mu.Lock()
	p.anchorPos = p.pos()
	p.anchorTrue = TrueNow()
	p.paused = paused
	p.mu.Unlock()
	kind := CALL_PLAY
	if paused {
		kind = CALL_PAUSE
	}
	p.record(kind)
	return nil
}

// Seek jumps this player to pos.
func (p *FakePlayer) Seek(pos time.Duration) error {
	p.mu.Lock()
	p.anchorPos = pos
	p.anchorTrue = TrueNow()
	p.mu.Unlock()
	p.record(CALL_SEEK)
	return nil
}

// SetSpeed changes this player's playback rate.
func (p *FakePlayer) SetSpeed(rate float64) error {
	p.mu.Lock()
	p.anchorPos = p.pos()
	p.anchorTrue = TrueNow()
	p.rate = rate
	p.mu.Unlock()
	p.record(CALL_SPEED)
	return nil
}

// SetDrift makes the player run fast (d > 0) or slow (d < 0) by fraction d,
// like a real player whose clock is off. It takes effect from now.
func (p *FakePlayer) SetDrift(d float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.anchorPos = p.pos()
	p.anchorTrue = TrueNow()
	p.drift = d
}
