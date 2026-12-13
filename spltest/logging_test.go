package spltest

import (
	"testing"
	"time"

	"p3/spl"
)

func TestFakePlayerLogsCalls(t *testing.T) {
	l := NewLog()
	p := NewFakePlayer()
	p.SetLog(l, "m1", func() spl.PlaybackState { return spl.PlaybackState{Seq: 7} })

	p.Seek(5 * time.Second)
	p.SetPaused(true)

	evs := l.Events()
	if len(evs) != 2 {
		t.Fatalf("events = %d, want 2", len(evs))
	}
	if evs[0].Kind != CALL_SEEK || evs[1].Kind != CALL_PAUSE {
		t.Fatalf("kinds = %v, %v; want CALL_SEEK, CALL_PAUSE", evs[0].Kind, evs[1].Kind)
	}
	for _, e := range evs {
		if e.Member != "m1" || e.State.Seq != 7 || e.PlayerPos != 5*time.Second {
			t.Fatalf("bad event: %+v", e)
		}
	}
}

func TestFakePlayerWithoutLogIsSilent(t *testing.T) {
	p := NewFakePlayer()
	p.Seek(time.Second) // must not panic with no log
}

func TestSamplerRecordsEveryMember(t *testing.T) {
	h := NewHarness(t, Options{N: 3})
	time.Sleep(100 * time.Millisecond)

	seen := map[string]int{}
	for _, e := range h.Log.Events() {
		if e.Kind == SAMPLE {
			seen[e.Member]++
		}
	}
	for _, m := range h.Members {
		if seen[m.ID] < 3 { // ~10 expected at 10 ms
			t.Fatalf("%s: %d samples, want at least 3", m.ID, seen[m.ID])
		}
	}
}

func TestPlayerCallsTaggedWithCommand(t *testing.T) {
	h := NewHarness(t, Options{N: 3})
	h.WaitReady()
	if _, err := h.Leader().Session.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}

	ok := Eventually(time.Second, func() bool {
		played := map[string]bool{}
		for _, e := range h.Log.Events() {
			if e.Kind == CALL_PLAY && e.State.Seq == 1 {
				played[e.Member] = true
			}
		}
		return len(played) == len(h.Members)
	})
	if !ok {
		t.Fatal("not every member logged CALL_PLAY for Seq 1")
	}
}
