package spl

// Replication unit tests: versions (Newer, P5), position math (PositionAt),
// stale/duplicate states ignored, leader ordering and scheduling of commands,
// majority ACKs and confirmation, duplicate commands applied once, and P8
// (retries, ErrNoMajority when the leader is silent).

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// stubs (for unit testing; no dependency on spltest)

type sentMsg struct {
	to string
	b  []byte
}

type stubTransport struct {
	mu     sync.Mutex
	sent   []sentMsg
	closed chan struct{}
}

func newStubTransport() *stubTransport {
	return &stubTransport{closed: make(chan struct{})}
}

func (t *stubTransport) Send(to string, b []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sent = append(t.sent, sentMsg{to, b})
	return nil
}

func (t *stubTransport) Recv() (string, []byte, error) {
	<-t.closed
	return "", nil, errors.New("closed")
}

func (t *stubTransport) Close() error { close(t.closed); return nil }

// sentTo returns the decoded messages sent to one member.
func (t *stubTransport) sentTo(id string) []message {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []message
	for _, s := range t.sent {
		if s.to == id {
			m, err := decode(s.b)
			if err == nil {
				out = append(out, m)
			}
		}
	}
	return out
}

func (t *stubTransport) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.sent)
}

type stubClock struct{ now time.Duration }

func (c *stubClock) Now() time.Duration { return c.now }
func (c *stubClock) After(d time.Duration) <-chan struct{} {
	ch := make(chan struct{})
	close(ch) // timers fire immediately; these tests don't check timing
	return ch
}

// newTestSession builds a member of group {A, B, C} where A is the leader.
func newTestSession(t *testing.T, id string) (*session, *stubClock, *stubTransport) {
	t.Helper()
	clk := &stubClock{now: 10 * time.Second}
	tr := newStubTransport()
	s := &session{
		config: Config{
			Leader: "A",
			ID:     id,
			Peers:  map[string]string{"A": "a", "B": "b", "C": "c"},
		},
		trans:     tr,
		clock:     clk,
		done:      make(chan struct{}),
		readings:  make(map[string]clockReading),
		nextCmdID: 1,
		state:     PlaybackState{Epoch: 1, Seq: 0, Rate: 1.0},
		acked:     make(map[string]PlaybackState),
		pending:   make(map[cmdKey]PlaybackState),
		waiters:   make(map[uint64]chan struct{}),
		applied:   make(map[cmdKey]bool),
		lastAck:   make(map[string]time.Duration),
		reported:  make(map[string]Status),
	}
	t.Cleanup(s.Leave)
	return s, clk, tr
}

// Newer

func TestNewer(t *testing.T) {
	v := func(e, s uint64) PlaybackState { return PlaybackState{Epoch: e, Seq: s} }
	tests := []struct {
		name string
		a, b PlaybackState
		want bool
	}{
		{"higher seq", v(1, 5), v(1, 4), true},
		{"lower seq", v(1, 4), v(1, 5), false},
		{"same version", v(1, 5), v(1, 5), false}, // duplicate is not newer; should be treated same as lower seq
		{"higher epoch beats higher seq", v(2, 1), v(1, 99), true},
		{"lower epoch loses", v(1, 99), v(2, 1), false},
	}
	for _, tc := range tests {
		if got := Newer(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: Newer(%v, %v) = %v, want %v", tc.name, tc.a, tc.b, got, tc.want)
		}
	}
}

// PositionAt

func TestPositionAt(t *testing.T) {
	sec := time.Second
	tests := []struct {
		name string
		st   PlaybackState
		now  time.Duration
		want time.Duration
	}{
		{"paused ignores time", PlaybackState{Playing: false, AnchorPos: 5 * sec, AnchorTime: 10 * sec, Rate: 1}, 99 * sec, 5 * sec},
		{"playing advances", PlaybackState{Playing: true, AnchorPos: 5 * sec, AnchorTime: 10 * sec, Rate: 1}, 13 * sec, 8 * sec},
		{"rate 2x", PlaybackState{Playing: true, AnchorPos: 0, AnchorTime: 10 * sec, Rate: 2}, 13 * sec, 6 * sec},
		{"before anchor time stays at anchor", PlaybackState{Playing: true, AnchorPos: 5 * sec, AnchorTime: 10 * sec, Rate: 1}, 9 * sec, 5 * sec},
		{"exactly at anchor time", PlaybackState{Playing: true, AnchorPos: 5 * sec, AnchorTime: 10 * sec, Rate: 1}, 10 * sec, 5 * sec},
	}
	for _, tc := range tests {
		if got := tc.st.PositionAt(tc.now); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Two members with the same state and the same group time show the same frame.
func TestPositionAtSameStateSameFrame(t *testing.T) {
	st := PlaybackState{Playing: true, AnchorPos: 62 * time.Second, AnchorTime: 5 * time.Second, Rate: 1}
	now := 8 * time.Second
	if st.PositionAt(now) != st.PositionAt(now) {
		t.Fatal("PositionAt is not deterministic")
	}
}

// handleState (P5: never go back)

func TestHandleStateIgnoresStaleAndDuplicate(t *testing.T) {
	s, _, _ := newTestSession(t, "B")
	st := func(e, q uint64) message {
		return message{Type: STATE, State: PlaybackState{Epoch: e, Seq: q, Rate: 1}}
	}
	version := func() (uint64, uint64) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.state.Epoch, s.state.Seq
	}

	steps := []struct {
		name         string
		msg          message
		wantE, wantS uint64
	}{
		{"newer is adopted", st(1, 2), 1, 2},
		{"older is ignored", st(1, 1), 1, 2},
		{"duplicate is ignored", st(1, 2), 1, 2},
		{"higher seq adopted", st(1, 3), 1, 3},
		{"higher epoch beats higher seq", st(2, 0), 2, 0},
		{"old epoch ignored", st(1, 50), 2, 0},
	}
	for _, step := range steps {
		s.handleState("A", step.msg)
		e, q := version()
		if e != step.wantE || q != step.wantS {
			t.Errorf("%s: version = (%d,%d), want (%d,%d)", step.name, e, q, step.wantE, step.wantS)
		}
	}
}

func TestHandleStateAdoptsFullState(t *testing.T) {
	s, _, _ := newTestSession(t, "B")
	want := PlaybackState{Epoch: 1, Seq: 4, Playing: true, AnchorPos: 62 * time.Second, AnchorTime: 12 * time.Second, Rate: 1.5}
	s.handleState("A", message{Type: STATE, State: want})
	if got := s.State(); got != want {
		t.Errorf("state = %+v, want %+v", got, want)
	}
}

// handleCommand (leader)

func TestHandleCommandPlay(t *testing.T) {
	s, clk, _ := newTestSession(t, "A")
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PLAY})

	got := s.State()
	if got.Seq != 1 || got.Epoch != 1 {
		t.Errorf("version = (%d,%d), want (1,1)", got.Epoch, got.Seq)
	}
	if !got.Playing {
		t.Error("Playing = false after PLAY")
	}
	if got.AnchorTime < clk.now+scheduleLead {
		t.Errorf("AnchorTime %v is not scheduled in the future (now %v)", got.AnchorTime, clk.now)
	}
}

func TestHandleCommandSeq(t *testing.T) {
	s, _, _ := newTestSession(t, "A")
	for i := uint64(1); i <= 3; i++ {
		s.handleCommand("B", message{Type: COMMAND, CmdID: i, Kind: PLAY})
		if got := s.State().Seq; got != i {
			t.Errorf("after command %d: Seq = %d, want %d", i, got, i)
		}
	}
}

func TestHandleCommandSeek(t *testing.T) {
	s, _, _ := newTestSession(t, "A")
	target := 62*time.Minute + 13*time.Second
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: SEEK, SeekPos: target})
	if got := s.State().AnchorPos; got != target {
		t.Errorf("AnchorPos = %v, want %v", got, target)
	}
}

// Pausing a playing video freezes it at the position it will have at the
// scheduled moment, not where it was when the state was last set.
func TestHandleCommandPauseFreezesAtScheduledPosition(t *testing.T) {
	s, clk, _ := newTestSession(t, "A")
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PLAY})
	playAnchor := s.State().AnchorTime

	clk.now += 5 * time.Second
	s.handleCommand("B", message{Type: COMMAND, CmdID: 2, Kind: PAUSE})

	got := s.State()
	if got.Playing {
		t.Error("Playing = true after PAUSE")
	}
	want := (clk.now + scheduleLead) - playAnchor // played from playAnchor until the pause takes effect
	if got.AnchorPos != want {
		t.Errorf("AnchorPos = %v, want %v", got.AnchorPos, want)
	}
}

func TestHandleCommandBroadcastsToOthersOnly(t *testing.T) {
	s, _, tr := newTestSession(t, "A")
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PAUSE})

	for _, id := range []string{"B", "C"} {
		msgs := tr.sentTo(id)
		if len(msgs) != 1 || msgs[0].Type != STATE || msgs[0].State.Seq != 1 {
			t.Errorf("member %s got %+v, want one STATE with Seq 1", id, msgs)
		}
	}
	if n := len(tr.sentTo("A")); n != 0 {
		t.Errorf("leader sent %d messages to itself", n)
	}
}

func TestHandleCommandIgnoredByNonLeader(t *testing.T) {
	s, _, tr := newTestSession(t, "B")
	s.handleCommand("C", message{Type: COMMAND, CmdID: 1, Kind: PLAY})
	if s.State().Seq != 0 {
		t.Error("non-leader changed its state")
	}
	if tr.count() != 0 {
		t.Error("non-leader broadcast something")
	}
}

func confirmsTo(tr *stubTransport, id string) []uint64 {
	var ids []uint64
	for _, m := range tr.sentTo(id) {
		if m.Type == CONFIRM {
			ids = append(ids, m.CmdID)
		}
	}
	return ids
}

func TestAckMajorityConfirms(t *testing.T) {
	s, _, tr := newTestSession(t, "A")
	s.handleCommand("B", message{Type: COMMAND, CmdID: 5, Kind: PLAY})
	if got := confirmsTo(tr, "B"); len(got) != 0 {
		t.Fatalf("confirmed with only the leader: %v", got)
	}
	s.handleAck("C", message{Type: ACK, State: s.State()}) // leader + C = 2 of 3
	if got := confirmsTo(tr, "B"); len(got) != 1 || got[0] != 5 {
		t.Fatalf("confirms to B = %v, want [5]", got)
	}
}

func TestHigherAckCoversOlder(t *testing.T) {
	s, _, tr := newTestSession(t, "A")
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PLAY})
	s.handleCommand("B", message{Type: COMMAND, CmdID: 2, Kind: PAUSE})
	s.handleAck("C", message{Type: ACK, State: s.State()}) // acks seq 2 only
	if got := confirmsTo(tr, "B"); len(got) != 2 {
		t.Fatalf("confirms to B = %v, want both", got)
	}
}

func TestStaleStateStillAcks(t *testing.T) {
	s, _, tr := newTestSession(t, "B")
	st := PlaybackState{Epoch: 1, Seq: 1, Rate: 1.0}
	s.handleState("A", message{Type: STATE, State: st})
	s.handleState("A", message{Type: STATE, State: st}) // duplicate
	acks := 0
	for _, m := range tr.sentTo("A") {
		if m.Type == ACK {
			acks++
		}
	}
	if acks != 2 {
		t.Fatalf("acks = %d, want 2", acks)
	}
}

func TestWaitConfirmed(t *testing.T) {
	s, clk, _ := newTestSession(t, "B")
	s.lastHeard = clk.now // B just heard from the leader, so it can submit
	id, err := s.Play()
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	s.handleConfirm("A", message{Type: CONFIRM, CmdID: id})
	if err := s.WaitConfirmed(id, time.Second); err != nil {
		t.Fatalf("confirmed command: err = %v", err)
	}
	id2, err := s.Pause() // never confirmed; stubClock timers fire at once
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if err := s.WaitConfirmed(id2, time.Second); err != ErrTimeout {
		t.Fatalf("unconfirmed command: err = %v, want ErrTimeout", err)
	}
}

func TestLeaderOwnCommandConfirms(t *testing.T) {
	s, _, _ := newTestSession(t, "A")
	s.handleAck("B", message{Type: ACK, State: s.State()}) // B is reachable
	id, err := s.Play()
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	s.handleAck("B", message{Type: ACK, State: s.State()}) // B acks the new state
	if err := s.WaitConfirmed(id, time.Second); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestJoinStartsAtNormalSpeed(t *testing.T) {
	tr := newStubTransport()
	t.Cleanup(func() { tr.Close() }) // stops recvLoop
	s, err := Join(Config{
		Leader: "A",
		ID:     "B", // not the leader, so no pollLoop is started
		Peers:  map[string]string{"A": "a", "B": "b", "C": "c"},
	}, tr, &stubClock{})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if got := s.State().Rate; got != 1.0 {
		t.Fatalf("Rate = %v, want 1.0", got)
	}
}

func TestDuplicateCommandAppliedOnce(t *testing.T) {
	s, _, _ := newTestSession(t, "A")
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PLAY})
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PLAY})
	if seq := s.State().Seq; seq != 1 {
		t.Fatalf("Seq = %d, want 1", seq)
	}
}

func TestDuplicateAfterConfirmResendsConfirm(t *testing.T) {
	s, _, tr := newTestSession(t, "A")
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PLAY})
	s.handleAck("C", message{Type: ACK, State: s.State()})
	s.handleCommand("B", message{Type: COMMAND, CmdID: 1, Kind: PLAY}) // CONFIRM was lost
	if got := confirmsTo(tr, "B"); len(got) != 2 {
		t.Fatalf("confirms to B = %v, want 2", got)
	}
	if seq := s.State().Seq; seq != 1 {
		t.Fatalf("Seq = %d, want 1", seq)
	}
}

func TestMemberNoMajorityWhenLeaderSilent(t *testing.T) {
	s, _, _ := newTestSession(t, "B") // lastHeard = 0, clock = 10 s
	if _, err := s.Play(); err != ErrNoMajority {
		t.Fatalf("err = %v, want ErrNoMajority", err)
	}
}

func TestLeaderNoMajorityWithoutAcks(t *testing.T) {
	s, _, _ := newTestSession(t, "A")
	if _, err := s.Play(); err != ErrNoMajority {
		t.Fatalf("no acks: err = %v, want ErrNoMajority", err)
	}
	s.handleAck("B", message{Type: ACK, State: s.State()})
	if _, err := s.Play(); err != nil {
		t.Fatalf("with B's ack: err = %v", err)
	}
}

func TestSubmitRetries(t *testing.T) {
	s, clk, tr := newTestSession(t, "B")
	s.lastHeard = clk.now
	s.Play() // never confirmed
	want := 1 + maxRetries
	for i := 0; i < 100 && len(tr.sentTo("A")) < want; i++ {
		time.Sleep(10 * time.Millisecond) // retry runs in a goroutine
	}
	if got := len(tr.sentTo("A")); got != want {
		t.Fatalf("COMMAND sends = %d, want %d", got, want)
	}
}
