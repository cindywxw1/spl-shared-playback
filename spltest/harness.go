// Test harness: starts a group of SPL members in one process, each with
// its own virtual clock and fake player, connected by one fake network and
// sharing one ground-truth log. Tests and benchmarks use it to run the
// group, inject faults through Net, and check properties from Log.

package spltest

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"p3/spl"
)

// Options configures a test group. Zero values give N perfect clocks on a
// network with no delay or loss.
type Options struct {
	N           int             // number of members; m0 is the leader
	Offsets     []time.Duration // per-member clock offset from true time (optional)
	Drifts      []float64       // per-member drift, e.g. 200e-6 for 200 ppm (optional)
	Seed        int64           // network RNG seed; 0 keeps the default
	SampleEvery time.Duration   // how often sampler logs each member (0 means 10ms)
}

// Member is one participant and everything the harness gave it.
type Member struct {
	ID      string
	Session spl.Session
	Clock   *VClock
	Player  *FakePlayer

	cfg  spl.Config
	down bool // crashed and not restarted yet; guarded by Harness.mu
}

// Harness is a group of members on one fake network, sharing one log.
type Harness struct {
	Net     *Network
	Log     *Log
	Members []*Member      // Members[0] is the leader
	mu      sync.Mutex     // held while sampling, crashing and restarting
	stop    chan struct{}  // closed to stop sampler
	wg      sync.WaitGroup // waits for sampler to exit
}

// NewHarness starts opts.N members and makes every one Leave when the
// test or benchmark ends.
func NewHarness(tb testing.TB, opts Options) *Harness {
	tb.Helper()
	ids := make([]string, opts.N)
	peers := make(map[string]string, opts.N)
	for i := range ids {
		ids[i] = fmt.Sprintf("m%d", i)
		peers[ids[i]] = ids[i] // fakenet routes by ID, so address = ID
	}

	h := &Harness{Net: NewNetwork(ids), Log: NewLog()}
	if opts.Seed != 0 {
		h.Net.SetSeed(opts.Seed)
	}

	for i, id := range ids {
		clk := NewVClock(at(opts.Offsets, i), at(opts.Drifts, i))
		cfg := spl.Config{Leader: ids[0], ID: id, Peers: peers}
		s, err := spl.Join(cfg, h.Net.Transport(id), clk)
		if err != nil {
			tb.Fatalf("Join %s: %v", id, err)
		}
		m := &Member{ID: id, Session: s, Clock: clk, cfg: cfg}
		m.attach(h.Log)
		h.Members = append(h.Members, m)
	}

	every := opts.SampleEvery
	if every == 0 {
		every = 10 * time.Millisecond
	}
	h.stop = make(chan struct{})
	h.wg.Add(1)
	go h.sample(every)

	tb.Cleanup(func() {
		close(h.stop)
		h.wg.Wait() // no samples once memebers begin leaving
		for _, m := range h.Members {
			m.Session.Leave()
		}
	})
	return h
}

// sample logs a snapshot of every member each tick until stop closes.
func (h *Harness) sample(every time.Duration) {
	defer h.wg.Done()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-t.C:
		}
		h.mu.Lock()
		for _, m := range h.Members {
			if !m.down {
				h.Log.Record(m.snapshot())
			}
		}
		h.mu.Unlock()
	}
}

// attach gives m's session a new player that logs to l.
func (m *Member) attach(l *Log) {
	m.Player = NewFakePlayer()
	m.Player.SetLog(l, m.ID, m.Session.State)
	m.Session.AttachPlayer(m.Player)
}

// Crash kills member id: its session and player stop without telling anyone.
func (h *Harness) Crash(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.Member(id)
	m.Player.SetLog(nil, "", nil) // a call already under way is not the new process's
	m.Session.Leave()             // sends nothing, so it looks like a kill to the group
	m.down = true
	h.Log.Record(Event{True: TrueNow(), Member: id, Kind: CRASH})
}

// Restart brings crashed member id back as a new process: same ID and
// address, but a new session and player that remember nothing. Pass
// m.Clock for a process restart, or a new VClock for a machine whose clock
// changed too.
func (h *Harness) Restart(tb testing.TB, id string, clk *VClock) {
	tb.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.Member(id)
	s, err := spl.Join(m.cfg, h.Net.Restart(id), clk)
	if err != nil {
		tb.Fatalf("Join %s after crash: %v", id, err)
	}
	m.Session, m.Clock = s, clk
	m.attach(h.Log)
	m.down = false
}

// snapshot is one SAMPLE event for this member, stamped with true time.
// True time is read before and after GroupNow, and the sample is stamped
// at the midpoint. If the goroutine was delayed during the read, the bound
// is widened by half the delay so P3 doesn't count it as clock error.
func (m *Member) snapshot() Event {
	before := TrueNow()
	gt, unc := m.Session.GroupNow()
	after := TrueNow()
	now := before + (after-before)/2
	unc += (after - before) / 2

	st := m.Session.State()
	_, _, status := m.Session.Position()
	pos, _ := m.Player.Position()
	return Event{
		True:        now,
		Member:      m.ID,
		Kind:        SAMPLE,
		State:       st,
		Status:      status,
		PlayerPos:   pos,
		TargetPos:   st.PositionAt(gt),
		GroupTime:   gt,
		Uncertainty: unc,
	}
}

// Leader returns the leader member.
func (h *Harness) Leader() *Member { return h.Members[0] }

// Member returns the member with the given ID, or nil.
func (h *Harness) Member(id string) *Member {
	for _, m := range h.Members {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// WaitReady waits two rebroadcast rounds so the leader has ACKs from a
// majority and members have heard from it. Commands issued earlier get
// ErrNoMajority.
func (h *Harness) WaitReady() {
	time.Sleep(time.Second)
}

// Eventually polls cond until it is true or timeout passes (true time).
func Eventually(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// at returns xs[i], or the zero value if xs is too short.
func at[T any](xs []T, i int) T {
	var zero T
	if i < len(xs) {
		return xs[i]
	}
	return zero
}
