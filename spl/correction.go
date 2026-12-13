package spl

// Correction loop: keeps the attached player on the group position by
// seeking on large gaps and nudging its speed on small ones.

import (
	"math"
	"time"
)

const (
	correctEvery = 100 * time.Millisecond // how often the loop checks the player
	seekGap      = 200 * time.Millisecond // gaps bigger than this are fixed by seeking
	nudgeGap     = 10 * time.Millisecond  // gaps smaller than this are left alone
	nudgeHorizon = time.Second            // a speed nudge aims to close the gap over this long
	maxNudge     = 0.05                   // a nudge changes speed by at most 5%
	seekSettle   = 500 * time.Millisecond // after a seek, wait this long before correcting
)

// correctionLoop periodically compares the attached player's position with
// the target position and seeks or adjusts speed to close the gap.
func (s *session) correctionLoop() {
	for {
		select {
		case <-s.clock.After(correctEvery):
		case <-s.done:
			return
		}
		s.correctOnce()
	}
}

// correctOnce makes one correction step. gap = target - player position,
// so a positive gap means the player is behind.
//   - no player, never synced, command not due yet, or just after a seek: nothing
//   - |gap| > seekGap: seek to the target
//   - paused: nothing (a paused player does not drift)
//   - |gap| > nudgeGap: speed up or slow down in proportion to the gap
//   - otherwise: back to normal speed
func (s *session) correctOnce() {
	s.playerMu.Lock()
	defer s.playerMu.Unlock()

	s.mu.Lock()
	p := s.player
	st := s.state
	now := s.clock.Now()
	groupNow := now + s.offsetLocked(now)
	speed := s.playerSpeed
	skip := p == nil || !s.synced || groupNow < st.AnchorTime || now < s.settleUntil
	s.mu.Unlock()
	if skip {
		return
	}

	pos, err := p.Position()
	if err != nil {
		return
	}
	target := st.PositionAt(groupNow)
	gap := target - pos

	if gap > seekGap || gap < -seekGap {
		p.Seek(target)
		p.SetPaused(!st.Playing)
		s.mu.Lock()
		s.settleUntil = s.clock.Now() + seekSettle
		s.mu.Unlock()
		return
	}
	if !st.Playing {
		return
	}

	want := st.Rate
	if gap > nudgeGap || gap < -nudgeGap {
		nudge := float64(gap) / float64(nudgeHorizon)
		nudge = math.Max(-maxNudge, math.Min(maxNudge, nudge))
		want = st.Rate * (1 + nudge)
	}
	if math.Abs(want-speed) < 0.001 {
		return // already close enough; don't spam the player
	}
	p.SetSpeed(want)
	s.mu.Lock()
	s.playerSpeed = want
	s.mu.Unlock()
}
