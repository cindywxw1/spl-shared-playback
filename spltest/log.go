package spltest

// Ground-truth log: every member event, stamped with the harness's true
// time, for the checkers to judge.

import (
	"sync"
	"time"

	"p3/spl"
)

// eventKind says what an Event records.
type eventKind int

const (
	SAMPLE     eventKind = iota // periodic snapshot of one member
	CALL_PAUSE                  // session called SetPaused(true) on the player
	CALL_PLAY                   // session called SetPaused(false) on the player
	CALL_SEEK                   // session called Seek on the player
	CALL_SPEED                  // session called SetSpeed on the player
	CRASH                       // the member's process died; it has no state until it restarts
)

// Event is one thing a member did, stamped with true time.
type Event struct {
	True        time.Duration     // true time when this was recorded
	Member      string            // which member it is about
	Kind        eventKind         // a sample or a player call
	State       spl.PlaybackState // the member's state; Epoch and Seq give the version
	Status      spl.Status        // SYNCED, RESYNCING or DISCONNECTED
	PlayerPos   time.Duration     // where the fake player actually is
	TargetPos   time.Duration     // where the session says it should be
	GroupTime   time.Duration     // the member's GroupNow()
	Uncertainty time.Duration     // the clock error bound it reported + half time to read
}

// Log is the ground-truth record the checker reads.
type Log struct {
	mu     sync.Mutex
	events []Event
}

// NewLog makes an empty log.
func NewLog() *Log {
	return &Log{}
}

// Record appends an event. Safe to call from many goroutines.
func (l *Log) Record(e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)

	i := len(l.events) - 1
	for i > 0 && l.events[i-1].True > l.events[i].True {
		l.events[i-1], l.events[i] = l.events[i], l.events[i-1]
		i--
	}

}

// Events returns everything recorded so far, in true-time order.
func (l *Log) Events() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Event, len(l.events))
	copy(out, l.events)
	return out
}
