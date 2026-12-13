package spl

// How Members() learns statuses:
//   - every member puts its own status in each ACK it sends the leader
//   - the leader combines those with how recently each member ACKed
//     (leaderViewLocked) and sends that view in every rebroadcast STATE
//   - a non-leader answers Members() from the leader's latest view, with
//     its own entry replaced by its own current status

import "time"

// Members returns each member's last known status.
func (s *session) Members() map[string]Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	if s.isLeader() {
		return s.leaderViewLocked(now)
	}

	me := s.statusLocked(now)
	out := make(map[string]Status, len(s.config.Peers))
	for id := range s.config.Peers {
		st, ok := s.peerStatus[id]
		// without a fresh view from the leader we know nothing about the others
		if !ok || me == DISCONNECTED {
			st = DISCONNECTED
		}
		out[id] = st
	}
	out[s.config.ID] = me
	return out
}

// leaderViewLocked is the leader's view of every member: its own status, and
// for each other member the status from its latest ACK, or DISCONNECTED if it
// has not ACKed within lostTimeout. Caller holds s.mu.
func (s *session) leaderViewLocked(now time.Duration) map[string]Status {
	out := make(map[string]Status, len(s.config.Peers))
	for id := range s.config.Peers {
		if id == s.config.ID {
			out[id] = s.statusLocked(now)
			continue
		}
		t, ok := s.lastAck[id]
		if !ok || now-t > lostTimeout {
			out[id] = DISCONNECTED
			continue
		}
		st, ok := s.reported[id]
		if !ok {
			st = RESYNCING
		}
		out[id] = st
	}
	return out
}
