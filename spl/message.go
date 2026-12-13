package spl

// Wire format: message types, JSON encoding, and the receive loop that
// dispatches each message to its handler.

import (
	"encoding/json"
	"time"
)

type msgType int

const (
	COMMAND msgType = iota
	STATE
	ACK
	CLOCK_POLL
	CLOCK_REPLY
	CLOCK_ADJUST
	CONFIRM
)

// cmdKind says which action a COMMAND message asks for.
type cmdKind int

const (
	PLAY cmdKind = iota
	PAUSE
	SEEK
)

type message struct {
	Type      msgType
	CmdID     uint64
	Kind      cmdKind
	SeekPos   time.Duration
	State     PlaybackState
	PollID    uint64
	Clock     time.Duration
	Synced    bool // CLOCK_REPLY: the sender has been adjusted to group time before
	Adjust    time.Duration
	Bound     time.Duration
	Status    Status            // ACK: the sender's own status
	Members   map[string]Status // STATE from the leader: its view of every member
	MediaHash string            // STATE from leader; hash of video file
}

// encode turns a message into bytes for Transport.Send.
func encode(m message) ([]byte, error) {
	return json.Marshal(m)
}

// decode turns bytes from Transport.Recv back into a message.
func decode(b []byte) (message, error) {
	var m message
	err := json.Unmarshal(b, &m)
	return m, err
}

// recvLoop reads messages from the Transport and hands each one to its
// handler until the session is closed.
func (s *session) recvLoop() {
	for {
		from, b, err := s.trans.Recv()
		if err != nil {
			return
		}
		msg, err := decode(b)
		if err != nil {
			continue
		}
		if from == s.config.Leader {
			s.mu.Lock()
			s.lastHeard = s.clock.Now()
			s.mu.Unlock()
		}
		switch msg.Type {
		case COMMAND:
			s.handleCommand(from, msg)
		case STATE:
			s.handleState(from, msg)
		case ACK:
			s.handleAck(from, msg)
		case CLOCK_POLL:
			s.handleClockPoll(from, msg)
		case CLOCK_REPLY:
			s.handleClockReply(from, msg)
		case CLOCK_ADJUST:
			s.handleClockAdjust(from, msg)
		case CONFIRM:
			s.handleConfirm(from, msg)
		}
	}

}
