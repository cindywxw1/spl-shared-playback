package spltest

// Harness self-tests: the fake harness behaves as
// specified, so failures in other tests are SPL's, not the harness's.

import (
	"testing"
	"time"
)

func TestHarnessStartsGroup(t *testing.T) {
	h := NewHarness(t, Options{N: 3})
	if len(h.Members) != 3 {
		t.Fatalf("members = %d, want 3", len(h.Members))
	}
	if h.Leader().ID != "m0" || h.Member("m2") == nil {
		t.Fatal("unexpected member IDs")
	}
}

func TestHarnessCommandReachesEveryone(t *testing.T) {
	h := NewHarness(t, Options{N: 3})
	h.WaitReady()

	id, err := h.Leader().Session.Play()
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	if err := h.Leader().Session.WaitConfirmed(id, time.Second); err != nil {
		t.Fatalf("WaitConfirmed: %v", err)
	}

	same := Eventually(time.Second, func() bool {
		want := h.Leader().Session.State()
		for _, m := range h.Members {
			if m.Session.State() != want {
				return false
			}
		}
		return true
	})
	if !same {
		t.Fatal("members did not converge on the leader's state")
	}
}
