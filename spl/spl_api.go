// Package spl keeps a video's play/pause/seek timeline in sync across a
// group of members. A fixed leader orders commands, schedules them slightly
// in the future on a shared group clock, and rebroadcasts the full playback
// state so lost messages and rejoining members catch up.
package spl

import (
	"errors"
	"time"
)

// Status says how well this member is following the group.
type Status int

const (
	SYNCED       Status = iota // clock error is small and the leader was heard recently
	RESYNCING                  // rejoining or catching up after a gap
	DISCONNECTED               // cannot reach the group
)

// PlaybackState is the one record every member replicates.
// Position while playing = AnchorPos + (group time now - AnchorTime) * Rate.
// Position while paused  = AnchorPos.
type PlaybackState struct {
	Epoch      uint64 // leader term; goes up on every election
	Seq        uint64 // command number within the epoch
	Playing    bool
	AnchorPos  time.Duration // video position at AnchorTime
	AnchorTime time.Duration // group time at which AnchorPos applies
	Rate       float64       // playback speed, normally 1.0
}

// Config describes the group. Membership is fixed for the duration of the watch party.
type Config struct {
	Leader    string
	ID        string            // this member's ID; must be a key in Peers
	Peers     map[string]string // member ID -> network address, including this member
	MediaHash string            // hash of the local video file; must match the group's
}

// Error types
var (
	ErrNoMajority    = errors.New("spl: cannot reach a majority")
	ErrTimeout       = errors.New("spl: timed out")
	ErrMediaMismatch = errors.New("spl: media does not match the group")
)

// Session is one member's handle on the group. Each machine has its own.
// Create one with Join (see spl_impl.go).
type Session interface {
	// Commands apply to the whole group. Each returns a command ID right
	// away, or ErrNoMajority if this member cannot reach a majority.
	Play() (uint64, error)
	Pause() (uint64, error)
	Seek(pos time.Duration) (uint64, error)

	// WaitConfirmed blocks until a majority has acknowledged the command,
	// or returns ErrTimeout.
	WaitConfirmed(id uint64, timeout time.Duration) error

	// Position is where the video should be right now, with an error bound.
	Position() (pos, uncertainty time.Duration, st Status)

	// GroupNow is the current group time, with an error bound.
	GroupNow() (t, uncertainty time.Duration)

	State() PlaybackState

	// Members maps each member ID to its last known status.
	Members() map[string]Status

	// AttachPlayer makes SPL keep p in sync with the group.
	AttachPlayer(p Player)

	Leave()
}

// Player wraps the local video player (mpv, or a fake one in tests).
// The application implements it; SPL calls it. It does no networking.
type Player interface {
	Position() (time.Duration, error)
	SetPaused(paused bool) error
	Seek(pos time.Duration) error // moves only this local player
	SetSpeed(rate float64) error
}

// Transport carries messages between members. Messages may be lost,
// duplicated or reordered. The real one wraps the net package; the test
// harness supplies a fake one.
type Transport interface {
	Send(to string, msg []byte) error
	Recv() (from string, msg []byte, err error) // blocks until a message arrives
	Close() error
}

// Clock is this member's local monotonic clock. All timing goes through
// it so tests can swap in a virtual clock with its own offset and drift.
type Clock interface {
	Now() time.Duration
	After(d time.Duration) <-chan struct{} // closes once d has passed on this clock
}
