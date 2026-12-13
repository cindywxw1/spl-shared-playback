package spl

import "time"

// joinWait is how long Join waits to hear the leader's media hash. The
// leader rebroadcasts every 500 ms, so this is normally about 0.5 s.
const joinWait = 2 * time.Second

// Media check: the leader puts its MediaHash in every STATE. A member whose
// hash differs ignores those states and never acks, so it can't change or
// follow the group, reports DISCONNECTED, and its commands fail with
// ErrMediaMismatch. An empty hash on either side skips the check.

// waitMedia blocks until this member has heard the leader's hash or
// joinWait passes, and reports ErrMediaMismatch if they differ. If the
// leader is not up yet it returns nil; a mismatch found later still
// blocks the member as above.
func (s *session) waitMedia() error {
	select {
	case <-s.heardLeader:
	case <-s.clock.After(joinWait):
	case <-s.done:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mismatch {
		return ErrMediaMismatch
	}
	return nil
}

// mediaOK records whether the leader's hash h matches this member's and
// wakes waitMedia the first time.
func (s *session) mediaOK(h string) bool {
	ok := h == "" || s.config.MediaHash == "" || h == s.config.MediaHash
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mismatch = !ok
	if !s.leaderSeen && s.heardLeader != nil {
		s.leaderSeen = true
		close(s.heardLeader)
	}
	return ok
}
