package main

// mpv over JSON IPC: commands, error replies, closed socket; TestRealMpv
// runs only if mpv is installed.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeMpv is a stand-in mpv IPC server. It records every command it gets,
// answers get_property time-pos with pos, and sends an event before each
// reply to check the player ignores events.
type fakeMpv struct {
	mu   sync.Mutex
	got  [][]any
	pos  float64
	ln   net.Listener
	conn net.Conn
}

func newFakeMpv(t *testing.T) (*fakeMpv, string) {
	t.Helper()
	sock := filepath.Join(os.TempDir(), fmt.Sprintf("spl-test-%d.sock", time.Now().UnixNano()))
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMpv{ln: ln, pos: 12.5}
	t.Cleanup(func() { ln.Close(); os.Remove(sock) })
	go f.serve()
	return f, sock
}

func (f *fakeMpv) serve() {
	conn, err := f.ln.Accept()
	if err != nil {
		return
	}
	f.mu.Lock()
	f.conn = conn
	f.mu.Unlock()
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		var req struct {
			Command   []any `json:"command"`
			RequestID int64 `json:"request_id"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		f.mu.Lock()
		f.got = append(f.got, req.Command)
		pos := f.pos
		f.mu.Unlock()

		fmt.Fprintf(conn, `{"event":"property-change","name":"pause"}`+"\n")
		resp := map[string]any{"request_id": req.RequestID, "error": "success"}
		if req.Command[0] == "get_property" && req.Command[1] == "time-pos" {
			resp["data"] = pos
		}
		if req.Command[0] == "bogus" {
			resp["error"] = "invalid parameter"
		}
		b, _ := json.Marshal(resp)
		conn.Write(append(b, '\n'))
	}
}

func (f *fakeMpv) commands() [][]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]any(nil), f.got...)
}

func TestMpvCommands(t *testing.T) {
	f, sock := newFakeMpv(t)
	p, err := dialMpv(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	if err := p.SetPaused(false); err != nil {
		t.Fatal(err)
	}
	if err := p.Seek(90 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err := p.SetSpeed(1.02); err != nil {
		t.Fatal(err)
	}
	pos, err := p.Position()
	if err != nil || pos != 12500*time.Millisecond {
		t.Fatalf("Position = %v, %v; want 12.5s", pos, err)
	}

	want := []string{
		`["set_property","pause",false]`,
		`["seek",90,"absolute+exact"]`,
		`["set_property","speed",1.02]`,
		`["get_property","time-pos"]`,
	}
	got := f.commands()
	if len(got) != len(want) {
		t.Fatalf("got %d commands, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		b, _ := json.Marshal(got[i])
		if string(b) != want[i] {
			t.Errorf("command %d = %s, want %s", i, b, want[i])
		}
	}
}

func TestMpvErrorReply(t *testing.T) {
	_, sock := newFakeMpv(t)
	p, err := dialMpv(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.request("bogus"); err == nil {
		t.Fatal("want error for a failed mpv command")
	}
}

func TestMpvDoneWhenClosed(t *testing.T) {
	f, sock := newFakeMpv(t)
	p, err := dialMpv(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.SetPaused(true) // make sure the fake has accepted

	f.mu.Lock()
	f.conn.Close() // like the user closing mpv's window
	f.mu.Unlock()
	select {
	case <-p.Done():
	case <-time.After(time.Second):
		t.Fatal("Done not closed after mpv went away")
	}
	if err := p.SetPaused(false); err == nil {
		t.Fatal("want error after mpv is gone")
	}
}

// TestRealMpv drives an actual mpv on a generated test video. Skipped when
// mpv isn't installed.
func TestRealMpv(t *testing.T) {
	if _, err := exec.LookPath("mpv"); err != nil {
		t.Skip("mpv not installed")
	}
	video := filepath.Join(t.TempDir(), "test.mkv")
	gen := exec.Command("mpv", "av://lavfi:testsrc=duration=30:size=320x240:rate=30",
		"--o="+video, "--of=matroska", "--ovc=mjpeg", "--length=30")
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("couldn't generate a test video: %v\n%s", err, out)
	}
	p, err := startMpv(video, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	// time-pos is unavailable until the file is loaded.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := p.Position(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mpv never reported a position")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := p.Seek(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	// mpv acks a seek before it finishes; time-pos keeps the old value until
	// the seek is done, so poll for it.
	var pos time.Duration
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pos, err = p.Position()
		if err == nil && pos >= 9900*time.Millisecond && pos <= 10100*time.Millisecond {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after Seek(10s), Position = %v, %v", pos, err)
}
