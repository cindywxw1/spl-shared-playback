package spl

// Session: Join, the session struct and its lock, and the read-only
// queries (Position, GroupNow, State).

import (
	"errors"
	"math/rand/v2"
	"sync"
	"time"
)

type session struct {
	config Config    // info about all peers + what's being watched
	trans  Transport // for communicating with leader
	clock  Clock     // for polling / updating time

	mu        sync.Mutex    // guards every field below
	done      chan struct{} // closed by Leave; every loop selects on it
	leaveOnce sync.Once     // makes Leave safe to call more than once

	state     PlaybackState // newest state this member has adopted
	player    Player        // nil until AttachPlayer
	nextCmdID uint64        // next ID to hand out from Play/Pause/Seek
	offset    time.Duration // base offset; GroupNow() = clock.Now() + offsetLocked(now)
	slewLeft  time.Duration // correction being slewed in, started at slewFrom
	slewFrom  time.Duration // local time the current slew started

	// every member: clock error bound
	syncBound time.Duration // error right after the last adjustment
	lastSync  time.Duration // local clock.Now() when that adjustment arrived
	synced    bool          // true once this member has been adjusted at least once

	// leader only: clock poll
	pollID   uint64                  // current poll round
	pollSent time.Duration           // local time this round was sent
	formed   bool                    // a round has averaged in at least one other member
	readings map[string]clockReading // member -> corrected reading this round

	// only for leaders - confirmation
	acked   map[string]PlaybackState // member -> highest version acked
	pending map[cmdKey]PlaybackState // unconfirmed command -> version it got

	waiters map[uint64]chan struct{} // cmdId -> closed once cmd is confirmed

	// leader only: duplicate commands + reachability
	applied map[cmdKey]bool          // every command ever applied
	lastAck map[string]time.Duration // local time of each member's latest ACK

	// member statuses (see members.go)
	reported   map[string]Status // leader only: status each member put in its latest ACK
	peerStatus map[string]Status // non-leaders: the leader's latest view of every member

	lastHeard time.Duration // last time heard from leader

	// correction loop (see correction.go)
	playerMu    sync.Mutex    // held around every player call to schedule and player don't interleave
	playerSpeed float64       // speed last given to the player
	settleUntil time.Duration // local time before which correction waits, after seek

	// media check (see media.go)
	mismatch    bool          // the leader's media hash differs from ours
	leaderSeen  bool          // heardLeader has been closed
	heardLeader chan struct{} // closed on the first STATE from the leader
}

// uniquely identify a command
type cmdKey struct {
	origin string
	id     uint64
}

// Join creates this member's Session and starts it running.
func Join(config Config, trans Transport, clock Clock) (Session, error) {
	s := &session{
		config:      config,
		trans:       trans,
		clock:       clock,
		done:        make(chan struct{}),
		state:       PlaybackState{Rate: 1.0},
		nextCmdID:   firstCmdID(),
		readings:    make(map[string]clockReading),
		acked:       make(map[string]PlaybackState),
		pending:     make(map[cmdKey]PlaybackState),
		waiters:     make(map[uint64]chan struct{}),
		applied:     make(map[cmdKey]bool),
		lastAck:     make(map[string]time.Duration),
		reported:    make(map[string]Status),
		playerSpeed: 1.0,
		heardLeader: make(chan struct{}),
	}
	go s.recvLoop()
	go s.correctionLoop()
	// only the leader polls everyone's clocks
	if config.ID == config.Leader {
		go s.pollLoop()
		go s.rebroadcastLoop()
	} else if config.MediaHash != "" {
		if err := s.waitMedia(); err != nil {
			s.Leave()
			return nil, err
		}
	}
	return s, nil
}

// firstCmdID picks a random starting command ID. A member that crashes and
// restarts forgets which IDs it used, and the leader would drop a reused ID
// as a duplicate. The top bit stays clear so counting up cannot overflow.
func firstCmdID() uint64 {
	return rand.Uint64() >> 1
}

// Play asks the group to start playing.
func (s *session) Play() (uint64, error) {
	return s.submit(message{Type: COMMAND, Kind: PLAY})
}

// Pause asks the group to pause.
func (s *session) Pause() (uint64, error) {
	return s.submit(message{Type: COMMAND, Kind: PAUSE})
}

// Seek asks the group to jump to pos.
func (s *session) Seek(pos time.Duration) (uint64, error) {
	return s.submit(message{Type: COMMAND, Kind: SEEK, SeekPos: pos})
}

// WaitConfirmed blocks until command id is confirmed or timeout passes.
func (s *session) WaitConfirmed(id uint64, timeout time.Duration) error {
	s.mu.Lock()
	ch, ok := s.waiters[id]
	s.mu.Unlock()
	if !ok {
		return errors.New("spl: unknown command")
	}
	select {
	case <-ch: // if already confirmed, return now
		return nil
	default:
	}
	select {
	case <-ch: // wait until whichever comes first: confirm, timeout, Leave
		return nil
	case <-s.clock.After(timeout):
		return ErrTimeout
	case <-s.done:
		return ErrTimeout
	}
}

// Position returns where the video should be right now, how far off that
// can be, and this member's status. While playing, a clock error of e moves
// the position by e × Rate; while paused the position does not depend on
// the clock, so its uncertainty is 0.
func (s *session) Position() (pos, uncertainty time.Duration, st Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now() // read once so every value describes the same moment
	groupNow := now + s.offsetLocked(now)

	pos = s.state.PositionAt(groupNow)
	if s.state.Playing {
		uncertainty = time.Duration(float64(s.boundLocked(now)) * s.state.Rate)
	}
	return pos, uncertainty, s.statusLocked(now)
}

// GroupNow returns the current group time.
func (s *session) GroupNow() (t, uncertainty time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	return now + s.offsetLocked(now), s.boundLocked(now)
}

// State returns the current playback state.
func (s *session) State() PlaybackState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// AttachPlayer makes the session keep p in sync with the group.
func (s *session) AttachPlayer(p Player) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.player = p
}

// shutdown stops every loop and closes the transport. Called once, by Leave.
func (s *session) shutdown() {
	close(s.done)
	s.trans.Close()
}

// Leave stops the session and closes its transport. Safe to call more than once.
func (s *session) Leave() {
	s.leaveOnce.Do(s.shutdown)
}
