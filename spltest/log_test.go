package spltest

import (
	"sync"
	"testing"
	"time"
)

func TestLogSortedAndComplete(t *testing.T) {
	l := NewLog()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 20; i > 0; i-- { // recorded in descending order
				l.Record(Event{True: time.Duration(i) * time.Millisecond})
			}
		}(g)
	}
	wg.Wait()

	evs := l.Events()
	if len(evs) != 80 {
		t.Fatalf("got %d events, want 80", len(evs))
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].True < evs[i-1].True {
			t.Fatalf("not sorted at index %d", i)
		}
	}
}

func TestLogEmpty(t *testing.T) {
	l := NewLog()
	if evs := l.Events(); len(evs) != 0 {
		t.Fatalf("got %d events, want 0", len(evs))
	}
}

func TestLogEventsReturnsCopy(t *testing.T) {
	l := NewLog()
	l.Record(Event{True: time.Millisecond, Member: "A"})

	evs := l.Events()
	evs[0].Member = "tampered"

	if got := l.Events()[0].Member; got != "A" {
		t.Fatalf("log was changed through the returned slice: Member = %q", got)
	}
}

func TestLogEqualTimesKeepRecordedOrder(t *testing.T) {
	l := NewLog()
	l.Record(Event{True: time.Millisecond, Member: "A"})
	l.Record(Event{True: time.Millisecond, Member: "B"})
	l.Record(Event{True: time.Millisecond, Member: "C"})

	evs := l.Events()
	for i, want := range []string{"A", "B", "C"} {
		if evs[i].Member != want {
			t.Errorf("index %d: Member = %q, want %q", i, evs[i].Member, want)
		}
	}
}

func TestLogRecordAfterRead(t *testing.T) {
	l := NewLog()
	l.Record(Event{True: 2 * time.Millisecond, Member: "A"})
	_ = l.Events()
	l.Record(Event{True: time.Millisecond, Member: "B"}) // earlier than the first

	evs := l.Events()
	if len(evs) != 2 {
		t.Fatalf("got %d events, want 2", len(evs))
	}
	if evs[0].Member != "B" || evs[1].Member != "A" {
		t.Errorf("order = %s, %s; want B, A", evs[0].Member, evs[1].Member)
	}
}
