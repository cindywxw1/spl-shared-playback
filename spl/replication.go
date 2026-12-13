package spl

// Replication: the leader orders commands, schedules them scheduleLead ahead,
// and rebroadcasts the state; followers adopt newer states, ACK, and retry their
// own commands until a majority confirms them.

import (
	"errors"
	"time"
)

const (
	scheduleLead        = 100 * time.Millisecond // how far ahead the leader schedules a command
	rebroadcastInterval = 500 * time.Millisecond // to handle dropped msgs,m embers, etc
	retryInterval       = 200 * time.Millisecond
	maxRetries          = 5           // ~1 s of retries, P8's bound
	reachTimeout        = time.Second // matches the SYNCED "heard from leader" rule
)

// isLeader reports whether this member is the leader.
func (s *session) isLeader() bool {
	return s.config.ID == s.config.Leader
}

func Newer(a, b PlaybackState) bool {
	if a.Epoch != b.Epoch {
		return a.Epoch > b.Epoch
	}
	return a.Seq > b.Seq
}

func (st PlaybackState) PositionAt(groupNow time.Duration) time.Duration {
	if !st.Playing {
		return st.AnchorPos
	}
	elapsed := groupNow - st.AnchorTime
	if elapsed < 0 {
		elapsed = 0
	}
	return st.AnchorPos + time.Duration(float64(elapsed)*st.Rate)
}

// submit sends a command to the leader, retransmitting until it is
// answered, and returns the command's ID.
func (s *session) submit(m message) (uint64, error) {
	if m.Type != COMMAND {
		return 0, errors.New("submit called with non-COMMAND message")
	}
	s.mu.Lock()
	mismatch := s.mismatch
	s.mu.Unlock()
	if mismatch {
		return 0, ErrMediaMismatch
	}
	if !s.canReachMajority() {
		return 0, ErrNoMajority
	}
	s.mu.Lock()
	id := s.nextCmdID
	s.waiters[id] = make(chan struct{})
	s.nextCmdID++
	s.mu.Unlock()

	m.CmdID = id

	if s.isLeader() {
		s.handleCommand(s.config.ID, m)
		return id, nil
	}

	bytes, err := encode(m)
	if err != nil {
		return 0, err
	}

	err = s.trans.Send(s.config.Leader, bytes)
	if err != nil {
		return 0, err
	}

	go s.retry(id, bytes)
	return id, nil
}

// retry re-sends a command until it is confirmed, maxRetries runs out, or
// the session closes. Giving up keeps an old command from being applied
// long after it was pressed (e.g. once a partition heals).
func (s *session) retry(id uint64, b []byte) {
	s.mu.Lock()
	ch := s.waiters[id]
	s.mu.Unlock()
	for i := 0; i < maxRetries; i++ {
		select {
		case <-ch:
			return
		case <-s.done:
			return
		case <-s.clock.After(retryInterval):
		}
		s.trans.Send(s.config.Leader, b)
	}
}

// canReachMajority reports whether a command could be confirmed now.
// A member needs to hear from the leader; the leader needs recent ACKs
// from a majority (counting itself).
func (s *session) canReachMajority() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	if !s.isLeader() {
		return now-s.lastHeard < reachTimeout
	}
	count := 1
	for _, t := range s.lastAck {
		if now-t < reachTimeout {
			count++
		}
	}
	return count > len(s.config.Peers)/2
}

// broadcast sends m to every member except this one.
func (s *session) broadcast(m message) {
	b, err := encode(m)
	if err != nil {
		return
	}
	for id := range s.config.Peers {
		if id != s.config.ID {
			s.trans.Send(id, b) // errors are treated like a drop
		}
	}
}

func (s *session) rebroadcastLoop() {
	for {
		select {
		case <-s.clock.After(rebroadcastInterval):
		case <-s.done:
			return
		}
		s.mu.Lock()
		st := s.state
		members := s.leaderViewLocked(s.clock.Now())
		s.mu.Unlock()
		s.broadcast(message{Type: STATE, State: st, Members: members, MediaHash: s.config.MediaHash})
	}
}

// handleCommand runs on the leader: it assigns the next version, schedules
// the command, and broadcasts the new state to every member.
func (s *session) handleCommand(from string, m message) {
	if !s.isLeader() {
		return
	}
	k := cmdKey{origin: from, id: m.CmdID}
	s.mu.Lock()
	if s.applied[k] {
		_, pending := s.pending[k]
		s.mu.Unlock()
		if !pending { // already confirmed & the CONFIRM was likelu lost
			s.sendConfirms([]cmdKey{k})
		}
		return
	}
	s.applied[k] = true
	s.mu.Unlock()

	now, _ := s.GroupNow()

	s.mu.Lock()
	effectiveAt := now + scheduleLead
	next := s.state
	next.Seq++
	next.AnchorTime = effectiveAt
	next.AnchorPos = s.state.PositionAt(effectiveAt) // where the video will be by then
	switch m.Kind {
	case PLAY:
		next.Playing = true
	case PAUSE:
		next.Playing = false
	case SEEK:
		next.AnchorPos = m.SeekPos
	}
	s.state = next
	s.pending[cmdKey{origin: from, id: m.CmdID}] = next
	s.mu.Unlock()

	s.schedule(next)
	s.broadcast(message{Type: STATE, State: next, MediaHash: s.config.MediaHash})
}

// handleState runs on every member: it adopts the state if it is newer
// than the current one, then acks. States from a leader playing a
// different video are ignored (see media.go).
func (s *session) handleState(from string, m message) {
	if from == s.config.Leader && !s.mediaOK(m.MediaHash) {
		return // different video: don't follow the leader or ack
	}
	s.mu.Lock()
	adopted := Newer(m.State, s.state)
	if adopted {
		s.state = m.State
	}
	if m.Members != nil && from == s.config.Leader {
		s.peerStatus = m.Members
	}
	v := s.state
	me := s.statusLocked(s.clock.Now())
	s.mu.Unlock()

	if adopted {
		s.schedule(v)
	}
	if b, err := encode(message{Type: ACK, State: v, Status: me}); err == nil {
		s.trans.Send(s.config.Leader, b)
	}
}

// handleAck runs on the leader: it counts acks and marks the command
// confirmed once a majority has acknowledged it.
func (s *session) handleAck(from string, m message) {
	if !s.isLeader() {
		return
	}
	s.mu.Lock()
	s.lastAck[from] = s.clock.Now() // member reachable
	s.reported[from] = m.Status
	if Newer(m.State, s.acked[from]) {
		s.acked[from] = m.State
	}
	done := s.confirmedLocked()
	s.mu.Unlock()
	s.sendConfirms(done)
}

// removes and returns every pending command that a majority
// (counting the leader) has acked. Caller holds s.mu.
func (s *session) confirmedLocked() []cmdKey {
	var done []cmdKey
	for k, v := range s.pending {
		count := 1 // the leader has it
		for _, a := range s.acked {
			if !Newer(v, a) { // a >= v
				count++
			}
		}
		if count > len(s.config.Peers)/2 {
			done = append(done, k)
			delete(s.pending, k)
		}
	}
	return done
}

// sendConfirms tells each command's issuer it is confirmed. The leader's
// own commands are confirmed locally.
func (s *session) sendConfirms(done []cmdKey) {
	for _, k := range done {
		if k.origin == s.config.ID {
			s.handleConfirm(k.origin, message{CmdID: k.id})
			continue
		}
		if b, err := encode(message{Type: CONFIRM, CmdID: k.id}); err == nil {
			s.trans.Send(k.origin, b)
		}
	}
}

// handleConfirm wakes WaitConfirmed for one of this member's commands.
func (s *session) handleConfirm(from string, m message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.waiters[m.CmdID]
	if !ok {
		return
	}
	select {
	case <-ch: // already closed: duplicate CONFIRM
	default:
		close(ch)
	}
}

// schedule applies st to the player at its scheduled group time, or
// immediately at the correct position if it is already late.
func (s *session) schedule(st PlaybackState) {
	go func() {
		now, _ := s.GroupNow()
		if wait := st.AnchorTime - now; wait > 0 {
			select {
			case <-s.clock.After(wait):
			case <-s.done:
				return
			}
		}
		s.playerMu.Lock()
		defer s.playerMu.Unlock()
		now, _ = s.GroupNow() // after taking playerMu, which may have waited
		s.mu.Lock()
		p := s.player
		outdated := Newer(s.state, st)
		s.mu.Unlock()
		if p == nil || outdated {
			return
		}
		p.Seek(st.PositionAt(now))
		p.SetPaused(!st.Playing)
		p.SetSpeed(st.Rate)
		s.mu.Lock()
		s.playerSpeed = st.Rate
		s.settleUntil = s.clock.Now() + seekSettle
		s.mu.Unlock()
	}()
}
