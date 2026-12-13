package spltest

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"
)

// BenchmarkCommandDelay: time to confirm and to switch players vs. one-way
// delay (P8, P2).

// benchSettle lets two clock rounds finish at the benchmark's delay.
// Benchmarks can't wait for SYNCED instead: its 25 ms bound is out of reach
// once the one-way delay passes about 12 ms.
const benchSettle = 5 * time.Second

// newBenchGroup starts 3 members with different offsets and drifts, with
// every message taking between min and max, and waits for group time to
// settle.
func newBenchGroup(tb testing.TB, min, max time.Duration) *Harness {
	tb.Helper()
	h := NewHarness(tb, Options{
		N:           3,
		Offsets:     []time.Duration{0, 40 * time.Millisecond, -30 * time.Millisecond},
		Drifts:      []float64{0, 200e-6, -200e-6},
		SampleEvery: time.Second, // player calls are logged anyway
	})
	h.Net.SetDelay(min, max)
	time.Sleep(benchSettle)
	return h
}

// BenchmarkCommandDelay measures how long a command takes at each one-way
// network delay (I10a):
//
//   - follower-confirm, leader-confirm: from the call until WaitConfirmed
//     returns, for a command issued by a follower or by the leader
//   - change: from a follower's call until the last player changed
//
// Each delay needs 5 s of setup, so run it with a fixed count:
//
//	go test ./spltest -run '^$' -bench CommandDelay -benchtime 50x
func BenchmarkCommandDelay(b *testing.B) {
	for _, ms := range []int{0, 5, 10, 25, 50, 100} {
		b.Run(fmt.Sprintf("delay=%dms", ms), func(b *testing.B) {
			d := time.Duration(ms) * time.Millisecond
			h := newBenchGroup(b, d, d)
			var follower, leader, change []time.Duration
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				// play then pause, so the group is paused again every round
				c, ch, _ := timeCommand(b, h, h.Member("m1"), CALL_PLAY)
				follower, change = append(follower, c), append(change, ch)
				c, _, _ = timeCommand(b, h, h.Leader(), CALL_PAUSE)
				leader = append(leader, c)
			}
			b.StopTimer()
			b.ReportMetric(0, "ns/op") // a round is two commands plus waiting: not meaningful
			reportStats(b, "follower-confirm", follower)
			reportStats(b, "leader-confirm", leader)
			reportStats(b, "change", change)
		})
	}
}

// timeCommand has m issue a play or pause (kind is the player call it should
// cause). It returns the time until the command was confirmed, the time until
// the last member's player made that call, and how long after the first
// member's player that was.
func timeCommand(b *testing.B, h *Harness, m *Member, kind eventKind) (confirm, change, skew time.Duration) {
	b.Helper()
	issue := m.Session.Play
	if kind == CALL_PAUSE {
		issue = m.Session.Pause
	}
	start := TrueNow()
	id, err := issue()
	if err != nil {
		b.Fatalf("%s command: %v", m.ID, err)
	}
	if err := m.Session.WaitConfirmed(id, 3*time.Second); err != nil {
		b.Fatalf("%s command not confirmed: %v", m.ID, err)
	}
	confirm = TrueNow() - start

	var first, last time.Duration
	if !Eventually(3*time.Second, func() bool {
		var ok bool
		first, last, ok = changes(h, kind, start)
		return ok
	}) {
		b.Fatalf("not every player changed after %s's command", m.ID)
	}
	return confirm, last - start, last - first
}

// changes returns when the first and the last member's player made a call of
// this kind after start (each member's first such call), or false if some
// member has not made one yet.
func changes(h *Harness, kind eventKind, start time.Duration) (first, last time.Duration, ok bool) {
	seen := map[string]bool{}
	for _, e := range h.Log.Events() { // in time order
		if e.Kind != kind || e.True < start || seen[e.Member] {
			continue
		}
		if len(seen) == 0 {
			first = e.True
		}
		last = e.True
		seen[e.Member] = true
	}
	return first, last, len(seen) == len(h.Members)
}

// reportStats reports the mean, 95th percentile and worst of xs in ms.
func reportStats(b *testing.B, name string, xs []time.Duration) {
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	var sum time.Duration
	for _, x := range xs {
		sum += x
	}
	b.ReportMetric(ms(sum)/float64(len(xs)), name+"-mean-ms")
	b.ReportMetric(ms(percentile(xs, 0.95)), name+"-p95-ms")
	b.ReportMetric(ms(slices.Max(xs)), name+"-worst-ms")
}

// percentile returns the smallest value at least fraction p of xs are at or
// below (nearest rank). xs must not be empty.
func percentile(xs []time.Duration, p float64) time.Duration {
	s := slices.Clone(xs)
	slices.Sort(s)
	rank := int(math.Ceil(p * float64(len(s))))
	return s[max(rank, 1)-1]
}

func TestPercentile(t *testing.T) {
	var xs []time.Duration
	for i := 20; i >= 1; i-- { // unsorted on purpose
		xs = append(xs, time.Duration(i))
	}
	for _, tc := range []struct {
		p    float64
		want time.Duration
	}{{0, 1}, {0.5, 10}, {0.95, 19}, {1, 20}} {
		if got := percentile(xs, tc.p); got != tc.want {
			t.Errorf("percentile(%v) = %d, want %d", tc.p, got, tc.want)
		}
	}
	if xs[0] != 20 {
		t.Error("percentile reordered its input")
	}
}
