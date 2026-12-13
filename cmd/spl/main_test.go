package main

// Demo CLI: flag parsing, output, a three-member run, and disconnect.

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"p3/spl"
)

// stubSession is a Session whose Position status and Members are set by the
// test. Calling any other method panics (the embedded interface is nil).
type stubSession struct {
	spl.Session
	me      spl.Status
	members map[string]spl.Status
}

func (s stubSession) Position() (time.Duration, time.Duration, spl.Status) { return 0, 0, s.me }
func (s stubSession) Members() map[string]spl.Status                       { return s.members }

func TestParsePeers(t *testing.T) {
	p, err := parsePeers("m0=127.0.0.1:9000, m1=127.0.0.1:9001")
	if err != nil || len(p) != 2 || p["m1"] != "127.0.0.1:9001" {
		t.Fatalf("parsePeers = %v, %v", p, err)
	}
	for _, bad := range []string{"", "m0", "m0=", "=x:1", "m0=a:1,m0=b:2"} {
		if _, err := parsePeers(bad); err == nil {
			t.Errorf("parsePeers(%q): want error", bad)
		}
	}
}

func TestReady(t *testing.T) {
	S, R, D := spl.SYNCED, spl.RESYNCING, spl.DISCONNECTED
	cases := []struct {
		name    string
		me      spl.Status
		members map[string]spl.Status
		want    bool
	}{
		{"all synced", S, map[string]spl.Status{"m0": S, "m1": S, "m2": S}, true},
		{"bare majority", S, map[string]spl.Status{"m0": S, "m1": S, "m2": D}, true},
		{"only me", S, map[string]spl.Status{"m0": S, "m1": R, "m2": D}, false},
		{"me not synced", R, map[string]spl.Status{"m0": R, "m1": S, "m2": S}, false},
		{"half of four", S, map[string]spl.Status{"m0": S, "m1": S, "m2": D, "m3": D}, false},
	}
	for _, c := range cases {
		if got, _, _ := ready(stubSession{me: c.me, members: c.members}); got != c.want {
			t.Errorf("%s: ready = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFmtPos(t *testing.T) {
	if got := fmtPos(83*time.Second + 250*time.Millisecond); got != "1:23.250" {
		t.Fatalf("fmtPos = %q, want 1:23.250", got)
	}
}

// safeBuf is a bytes.Buffer that run's goroutines can write concurrently.
type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startCLIs runs n CLIs on loopback with m0 as leader and returns a pipe
// to type into each one and a buffer of each one's output. They all quit
// when the test ends.
func startCLIs(t *testing.T, n int) ([]*io.PipeWriter, []*safeBuf) {
	t.Helper()
	var parts []string
	for i := 0; i < n; i++ {
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, fmt.Sprintf("m%d=%s", i, c.LocalAddr()))
		c.Close()
	}
	peers := strings.Join(parts, ",")

	var ins []*io.PipeWriter
	var outs []*safeBuf
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		r, w := io.Pipe()
		out := &safeBuf{}
		ins, outs = append(ins, w), append(outs, out)
		args := []string{"-id", fmt.Sprintf("m%d", i), "-leader", "m0", "-peers", peers}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := run(args, r, out); err != nil {
				t.Errorf("run: %v", err)
			}
		}()
	}
	t.Cleanup(func() {
		for _, w := range ins {
			w.Close() // end of input makes run return
		}
		wg.Wait()
	})
	return ins, outs
}

// waitFor polls until cond is true or timeout passes; on timeout it logs
// every CLI's output and fails with msg.
func waitFor(t *testing.T, outs []*safeBuf, timeout time.Duration, msg string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	for i, o := range outs {
		t.Logf("m%d output:\n%s", i, o)
	}
	t.Fatal(msg)
}

// TestRunThreeMembers starts three CLIs on loopback, types play into the
// leader immediately, and checks that it is confirmed and every member's
// player starts.
func TestRunThreeMembers(t *testing.T) {
	ins, outs := startCLIs(t, 3)

	// No sleep: run waits until the group is ready, so a command typed
	// right away is queued and still goes through. Type it into the leader,
	// the member that used to reject early commands.
	go io.WriteString(ins[0], "play\nstatus\n")

	waitFor(t, outs, 5*time.Second, "play was not confirmed and applied everywhere", func() bool {
		done := strings.Contains(outs[0].String(), "play: confirmed")
		for _, o := range outs {
			done = done && strings.Contains(o.String(), "] play")
		}
		return done
	})
}

// TestRunDisconnect cuts m2 off: its commands fail and the leader stops
// counting it. After reconnect it is back and can issue commands again.
func TestRunDisconnect(t *testing.T) {
	ins, outs := startCLIs(t, 3)
	waitFor(t, outs, 5*time.Second, "group never ready", func() bool {
		return strings.Contains(outs[2].String(), "ready:")
	})

	io.WriteString(ins[2], "disconnect\n")
	time.Sleep(1200 * time.Millisecond) // past reachTimeout: m2 has not heard the leader
	io.WriteString(ins[2], "play\n")
	waitFor(t, outs, 2*time.Second, "m2 could still issue commands while disconnected", func() bool {
		return strings.Contains(outs[2].String(), "play: can't reach a majority")
	})

	io.WriteString(ins[2], "reconnect\n")
	time.Sleep(1200 * time.Millisecond) // a rebroadcast or two to hear the leader again
	io.WriteString(ins[2], "play\n")
	waitFor(t, outs, 3*time.Second, "m2 could not issue commands after reconnect", func() bool {
		return strings.Contains(outs[2].String(), "play: confirmed")
	})
}
