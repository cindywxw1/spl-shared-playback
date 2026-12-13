package spltest

import (
	"testing"
	"time"
)

// BenchmarkSkew: player skew while playing (P1) and at a switch (P2) vs.
// delay and jitter.

const (
	steadyWindow = 20 * time.Second      // how long to watch the players while they play
	skewEvery    = 10 * time.Millisecond // how often to compare them
	skewCommands = 30                    // plays and pauses to time
)

// BenchmarkSkew measures how far apart the members' players are, at a steady
// delay and under jitter (I10b):
//
//   - steady: the gap between the furthest ahead and furthest behind player,
//     sampled while playing undisturbed
//   - switch: for one command, the time between the first and the last
//     player applying it
//
// Settings are one-way delays. A round takes about 35 s per setting, so run
// it once:
//
//	go test ./spltest -run '^$' -bench Skew -benchtime 1x
func BenchmarkSkew(b *testing.B) {
	for _, c := range []struct {
		name     string
		min, max time.Duration
	}{
		{"delay=0ms", 0, 0},
		{"delay=5ms", ms(5), ms(5)},
		{"delay=10ms", ms(10), ms(10)},
		{"delay=25ms", ms(25), ms(25)},
		{"delay=50ms", ms(50), ms(50)},
		{"delay=100ms", ms(100), ms(100)},
		{"delay=150ms", ms(150), ms(150)},
		{"jitter=0-10ms", 0, ms(10)},
		{"jitter=0-25ms", 0, ms(25)},
		{"jitter=0-50ms", 0, ms(50)},
		{"jitter=0-100ms", 0, ms(100)},
	} {
		b.Run(c.name, func(b *testing.B) {
			h := newBenchGroup(b, c.min, c.max)
			m1 := h.Member("m1")
			var steady, switches []time.Duration
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				timeCommand(b, h, m1, CALL_PLAY)
				time.Sleep(time.Second) // past the switch and the pause in correction after it
				steady = append(steady, watchPlayers(b, h)...)
				timeCommand(b, h, m1, CALL_PAUSE)

				for j := 0; j < skewCommands; j++ {
					kind := CALL_PLAY
					if j%2 == 1 {
						kind = CALL_PAUSE
					}
					_, _, skew := timeCommand(b, h, m1, kind)
					switches = append(switches, skew)
				}
			}
			b.StopTimer()
			b.ReportMetric(0, "ns/op") // a round is mostly waiting: not meaningful
			reportStats(b, "steady", steady)
			reportStats(b, "switch", switches)
		})
	}
}

// watchPlayers samples the gap between the furthest ahead and furthest
// behind player for steadyWindow.
func watchPlayers(b *testing.B, h *Harness) []time.Duration {
	b.Helper()
	var gaps []time.Duration
	for start := TrueNow(); TrueNow()-start < steadyWindow; time.Sleep(skewEvery) {
		gaps = append(gaps, playerGap(b, h))
	}
	return gaps
}

// playerGap returns the gap between the furthest ahead and furthest behind
// player right now. Positions are read one after another, so each is moved
// back to the time of the first by the time between the reads.
func playerGap(b *testing.B, h *Harness) time.Duration {
	b.Helper()
	var lo, hi, t0 time.Duration
	for i, m := range h.Members {
		pos, err := m.Player.Position()
		if err != nil {
			b.Fatal(err)
		}
		now := TrueNow()
		if i == 0 {
			t0, lo, hi = now, pos, pos
			continue
		}
		pos -= now - t0
		lo, hi = min(lo, pos), max(hi, pos)
	}
	return hi - lo
}
