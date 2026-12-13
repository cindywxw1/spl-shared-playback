package spl

// Clock sync: the leader runs a Berkeley-style round every pollInterval.
// Members step or slew to group time and report an error bound and status.

import "time"

const (
	pollInterval = 2 * time.Second        // one clock sync round
	maxDrift     = 400e-6                 // two clocks at 200 ppm each, drifting in opposite directions
	unsynced     = time.Hour              // bound reported before the first sync
	outlierSlack = 5 * time.Millisecond   // rtt/2 always allowed, so a fast LAN keeps every reading
	pollWait     = 300 * time.Millisecond // how long the leader waits for replies

	slewRate  = 0.05                   // a slew moves group time 50 ms per second of local time
	stepLimit = 100 * time.Millisecond // larger corrections jump instead of slewing

	syncedBound   = 25 * time.Millisecond // SYNCED needs a bound at most this
	leaderTimeout = 1 * time.Second       // SYNCED needs to have heard the leader this recently
	lostTimeout   = 3 * time.Second       // DISCONNECTED once the leader is silent this long
)

// clockReading is one member's answer to a poll, as seen by the leader.
type clockReading struct {
	diff time.Duration // member's group clock minus the leader's, corrected by rtt/2
	half time.Duration // rtt/2: the most this reading can be off

	synced bool // the member has been adjusted to group time before
}

// pollLoop runs on the leader: every 2 seconds it polls each member's
// clock, averages the readings, and sends each member its adjustment.
func (s *session) pollLoop() {
	for {
		s.mu.Lock()
		s.pollID++
		s.pollSent = s.clock.Now()
		s.readings = make(map[string]clockReading)
		id := s.pollID
		s.mu.Unlock()

		s.broadcast(message{
			Type:   CLOCK_POLL,
			PollID: id,
		})

		// wait for replies
		select {
		case <-s.clock.After(pollWait):
		case <-s.done:
			return
		}

		s.mu.Lock()
		adjusts := s.finishRoundLocked()
		s.mu.Unlock()

		for member, m := range adjusts {
			b, err := encode(m)
			if err != nil {
				continue
			}
			s.trans.Send(member, b) // errors are treated like a drop
		}

		// wait out the rest of the round
		select {
		case <-s.clock.After(pollInterval - pollWait):
		case <-s.done:
			return
		}
	}
}

// finishRoundLocked ends one poll round on the leader. It drops readings
// whose rtt/2 is much worse than the best one, averages the rest (the leader
// counts as a reading of 0), moves the leader's own clock to that average,
// and returns the CLOCK_ADJUST message for every member that replied,
// including dropped ones, which still move to the average but get a larger
// bound.
//
// Once the group has formed, a member that was never adjusted (it just
// started or restarted) is not averaged in: its raw clock says nothing about
// group time and could be seconds off, which would move everyone.
// Caller holds s.mu.
func (s *session) finishRoundLocked() map[string]message {
	// outliers: a reading is kept if its rtt/2 is within 3x the best one
	minHalf := time.Duration(-1)
	counts := func(r clockReading) bool { return r.synced || !s.formed }
	for _, r := range s.readings {
		if !counts(r) {
			continue
		}
		if minHalf < 0 || r.half < minHalf {
			minHalf = r.half
		}
	}
	limit := 3*minHalf + outlierSlack

	var sum, leaderBound time.Duration
	kept := 1 // the leader itself
	for _, r := range s.readings {
		if !counts(r) || r.half > limit {
			continue
		}
		sum += r.diff
		kept++
		// the average is only as good as its worst kept reading
		if r.half > leaderBound {
			leaderBound = r.half
		}
	}
	avg := sum / time.Duration(kept)
	if kept > 1 {
		s.formed = true
	}

	s.adjustLocked(s.clock.Now(), avg, leaderBound)

	adjusts := make(map[string]message, len(s.readings))
	for member, r := range s.readings {
		adjusts[member] = message{
			Type:   CLOCK_ADJUST,
			Adjust: avg - r.diff,
			Bound:  r.half + leaderBound,
		}
	}
	return adjusts
}

// handleClockPoll runs on a member: it replies with its local clock reading.
func (s *session) handleClockPoll(from string, m message) {
	s.mu.Lock()
	now := s.clock.Now()
	t := now + s.offsetLocked(now)
	synced := s.synced
	s.mu.Unlock()
	msg := message{
		Type:   CLOCK_REPLY,
		PollID: m.PollID,
		Clock:  t,
		Synced: synced,
	}
	b, err := encode(msg)
	if err != nil {
		return
	}
	s.trans.Send(from, b)
}

// handleClockReply runs on the leader: it records one member's reading
// for the current poll round.
func (s *session) handleClockReply(from string, m message) {
	s.mu.Lock()
	if s.pollID != m.PollID {
		s.mu.Unlock()
		return
	}
	now := s.clock.Now()
	rtt := now - s.pollSent
	diff := m.Clock + rtt/2 - (now + s.offsetLocked(now))
	s.readings[from] = clockReading{diff: diff, half: rtt / 2, synced: m.Synced}
	s.mu.Unlock()
}

// handleClockAdjust runs on a member: it moves the local offset toward
// group time, slewing small corrections so group time never runs backwards.
func (s *session) handleClockAdjust(from string, m message) {
	if from != s.config.Leader {
		return
	}
	s.mu.Lock()
	s.adjustLocked(s.clock.Now(), m.Adjust, m.Bound)
	s.mu.Unlock()
}

// adjustLocked applies one clock correction measured against the current
// (partly slewed) group clock. The measurement already reflects any slew in
// progress, so the new correction replaces what was left of the old one.
// Before the first sync, or when the correction is larger than stepLimit, it
// jumps at once; otherwise it slews. Caller holds s.mu.
func (s *session) adjustLocked(now, adj, bound time.Duration) {
	s.offset = s.offsetLocked(now) // keep the part of the old slew already applied
	s.slewLeft = 0
	s.slewFrom = now
	if !s.synced || adj > stepLimit || adj < -stepLimit {
		s.offset += adj
	} else {
		s.slewLeft = adj
	}
	s.syncBound = bound
	s.lastSync = now
	s.synced = true
}

// offsetLocked returns the offset in effect at local time now: the base
// offset plus however much of the current slew has been applied so far.
// Caller holds s.mu.
func (s *session) offsetLocked(now time.Duration) time.Duration {
	return s.offset + s.slewedLocked(now)
}

// slewedLocked returns how much of slewLeft has been applied by now.
// Caller holds s.mu.
func (s *session) slewedLocked(now time.Duration) time.Duration {
	done := time.Duration(float64(now-s.slewFrom) * slewRate)
	if done < 0 {
		done = 0 // local time before slewFrom: a clock that starts negative, before its first sync
	}
	switch {
	case s.slewLeft >= 0 && done >= s.slewLeft:
		return s.slewLeft
	case s.slewLeft < 0 && done >= -s.slewLeft:
		return s.slewLeft
	case s.slewLeft < 0:
		return -done
	default:
		return done
	}
}

// boundLocked returns this member's current clock error bound: the bound at
// the last sync, plus the drift that can have built up since, plus whatever
// part of the last correction has not been slewed in yet. Caller holds s.mu.
func (s *session) boundLocked(now time.Duration) time.Duration {
	if !s.synced {
		return unsynced
	}
	left := s.slewLeft - s.slewedLocked(now)
	if left < 0 {
		left = -left
	}
	return s.syncBound + time.Duration(float64(now-s.lastSync)*maxDrift) + left
}

// status reports whether this member is SYNCED, RESYNCING or DISCONNECTED.
func (s *session) status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(s.clock.Now())
}

// statusLocked is status for a caller that already holds s.mu.
//   - media hash differs from the leader's: DISCONNECTED
//   - never synced, or bound above syncedBound: RESYNCING
//   - a non-leader that has not heard the leader for lostTimeout: DISCONNECTED
//   - a non-leader that has not heard the leader for leaderTimeout: RESYNCING
//   - otherwise: SYNCED
func (s *session) statusLocked(now time.Duration) Status {
	if s.mismatch {
		return DISCONNECTED // different video: not part of the group
	}
	if !s.isLeader() {
		silent := now - s.lastHeard
		if s.synced && silent > lostTimeout {
			return DISCONNECTED
		}
		if silent > leaderTimeout {
			return RESYNCING
		}
	}
	if s.boundLocked(now) > syncedBound {
		return RESYNCING
	}
	return SYNCED
}
