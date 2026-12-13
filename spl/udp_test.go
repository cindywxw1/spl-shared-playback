package spl

import (
	"fmt"
	"net"
	"testing"
	"time"
)

// Real transport and clock: UDP send/receive, unknown senders ignored,
// Close unblocks Recv, monotonic real clock, and Join over real UDP.

// freeAddrs returns n loopback addresses with unused UDP ports.
func freeAddrs(t *testing.T, n int) []string {
	t.Helper()
	var out []string
	for i := 0; i < n; i++ {
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, c.LocalAddr().String())
		c.Close()
	}
	return out
}

// udpGroup makes a peers map m0..m(n-1) on free loopback ports.
func udpGroup(t *testing.T, n int) map[string]string {
	peers := map[string]string{}
	for i, a := range freeAddrs(t, n) {
		peers[fmt.Sprintf("m%d", i)] = a
	}
	return peers
}

// newUDP opens a transport for id and closes it when the test ends.
func newUDP(t *testing.T, id string, peers map[string]string) Transport {
	t.Helper()
	tr, err := NewUDPTransport(id, peers)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	return tr
}

func TestUDPSendRecv(t *testing.T) {
	peers := udpGroup(t, 2)
	a, b := newUDP(t, "m0", peers), newUDP(t, "m1", peers)

	if err := a.Send("m1", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	from, msg, err := b.Recv()
	if err != nil || from != "m0" || string(msg) != "hello" {
		t.Fatalf("Recv = %q, %q, %v; want m0, hello, nil", from, msg, err)
	}
	if err := a.Send("nobody", []byte("x")); err == nil {
		t.Fatal("Send to unknown peer: want error")
	}
}

func TestUDPIgnoresStrangers(t *testing.T) {
	peers := udpGroup(t, 2)
	b := newUDP(t, "m1", peers)

	// A raw datagram with no valid header, then one from an unknown ID.
	raw, err := net.Dial("udp", peers["m1"])
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.Write([]byte{5, 'x'})
	raw.Write(append([]byte{2}, "zz?"...))

	a := newUDP(t, "m0", peers)
	a.Send("m1", []byte("real"))

	from, msg, err := b.Recv()
	if err != nil || from != "m0" || string(msg) != "real" {
		t.Fatalf("Recv = %q, %q, %v; want m0, real, nil", from, msg, err)
	}
}

func TestUDPCloseUnblocksRecv(t *testing.T) {
	peers := udpGroup(t, 1)
	tr, err := NewUDPTransport("m0", peers)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { _, _, err := tr.Recv(); done <- err }()
	time.Sleep(20 * time.Millisecond)
	tr.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Recv after Close: want error")
		}
	case <-time.After(time.Second):
		t.Fatal("Recv still blocked after Close")
	}
}

func TestRealClock(t *testing.T) {
	c := NewRealClock()
	t0 := c.Now()
	select {
	case <-c.After(20 * time.Millisecond):
	case <-time.After(time.Second):
		t.Fatal("After never fired")
	}
	if d := c.Now() - t0; d < 20*time.Millisecond {
		t.Fatalf("Now advanced %v, want at least 20ms", d)
	}
}

// TestJoinOverUDP runs a real 3-member group on loopback and checks that a
// Play reaches everyone.
func TestJoinOverUDP(t *testing.T) {
	peers := udpGroup(t, 3)
	var sessions []Session
	for _, id := range []string{"m0", "m1", "m2"} {
		s, err := Join(Config{Leader: "m0", ID: id, Peers: peers}, newUDP(t, id, peers), NewRealClock())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Leave() })
		sessions = append(sessions, s)
	}

	time.Sleep(time.Second) // let clock sync and the first rebroadcast happen
	id, err := sessions[1].Play()
	if err != nil {
		t.Fatalf("Play: %v", err)
	}
	if err := sessions[1].WaitConfirmed(id, 2*time.Second); err != nil {
		t.Fatalf("WaitConfirmed: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if sessions[0].State() == sessions[1].State() && sessions[1].State() == sessions[2].State() &&
			sessions[0].State().Playing {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("states differ: %+v / %+v / %+v", sessions[0].State(), sessions[1].State(), sessions[2].State())
}
