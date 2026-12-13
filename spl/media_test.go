package spl

import (
	"errors"
	"testing"
)

// unit test
// Media check: a STATE with a different MediaHash is not adopted.

func TestHandleStateMedia(t *testing.T) {
	newer := PlaybackState{Epoch: 1, Seq: 1, Playing: true, Rate: 1}
	cases := []struct {
		name, mine, leaders string
		follows             bool
	}{
		{"same video", "aaa", "aaa", true},
		{"different video", "aaa", "bbb", false},
		{"leader sent no hash", "aaa", "", true},
		{"we have no hash", "", "bbb", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, clk, tr := newTestSession(t, "B")
			s.config.MediaHash = c.mine
			s.adjustLocked(clk.now, 0, 5*ms)
			s.lastHeard = clk.now
			s.handleState("A", message{Type: STATE, State: newer, MediaHash: c.leaders})

			adopted := s.State().Seq == 1
			acked := len(tr.sentTo("A")) > 0
			_, _, st := s.Position()
			_, err := s.Play()
			if c.follows {
				if !adopted || !acked || st != SYNCED || errors.Is(err, ErrMediaMismatch) {
					t.Errorf("adopted=%v acked=%v status=%v err=%v; want it to follow the leader", adopted, acked, st, err)
				}
				return
			}
			if adopted || acked || st != DISCONNECTED || !errors.Is(err, ErrMediaMismatch) {
				t.Errorf("adopted=%v acked=%v status=%v err=%v; want ignored, DISCONNECTED, ErrMediaMismatch", adopted, acked, st, err)
			}
		})
	}
}
