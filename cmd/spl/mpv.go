package main

// mpv Player: drives mpv over its JSON IPC socket.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// mpvTimeout bounds how long we wait for mpv to start or answer a request.
const mpvTimeout = 5 * time.Second

// mpvPlayer is the real Player. It controls an mpv process through mpv's
// JSON IPC socket: each request is one JSON line with a request_id, and mpv
// answers with a line carrying the same request_id. mpv also sends event
// lines (no request_id), which we ignore.
type mpvPlayer struct {
	conn net.Conn
	cmd  *exec.Cmd // nil when we only dialed an existing socket (tests)
	sock string    // socket file to remove on Close; "" if not ours

	mu      sync.Mutex                 // guards writes, nextID and waiting
	nextID  int64                      // last request_id handed out
	waiting map[int64]chan mpvResponse // request_id -> who is waiting for it
	dead    chan struct{}              // closed when the connection drops
}

// mpvResponse is one reply line from mpv.
type mpvResponse struct {
	RequestID int64           `json:"request_id"`
	Error     string          `json:"error"`
	Data      json.RawMessage `json:"data"`
	Event     string          `json:"event"`
}

// startMpv launches mpv paused on video and connects to its IPC socket.
func startMpv(video, id string) (*mpvPlayer, error) {
	if _, err := os.Stat(video); err != nil {
		return nil, err
	}
	sock := filepath.Join(os.TempDir(), fmt.Sprintf("spl-%s-%d.sock", id, os.Getpid()))
	os.Remove(sock) // leftover from a crashed run
	cmd := exec.Command("mpv",
		"--input-ipc-server="+sock,
		"--pause",         // the group decides when to play
		"--keep-open=yes", // stay on the last frame instead of exiting
		"--force-window=yes",
		"--title=SPL "+id,
		video)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting mpv (is it installed? brew install mpv): %w", err)
	}

	// mpv creates the socket shortly after starting; poll until we can dial it.
	deadline := time.Now().Add(mpvTimeout)
	for {
		p, err := dialMpv(sock)
		if err == nil {
			p.cmd, p.sock = cmd, sock
			return p, nil
		}
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			cmd.Wait()
			return nil, fmt.Errorf("mpv IPC socket never came up: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// dialMpv connects to an mpv IPC socket that already exists.
func dialMpv(sock string) (*mpvPlayer, error) {
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return nil, err
	}
	p := &mpvPlayer{conn: conn, waiting: map[int64]chan mpvResponse{}, dead: make(chan struct{})}
	go p.readLoop()
	return p, nil
}

// readLoop hands each reply to whoever sent the matching request.
func (p *mpvPlayer) readLoop() {
	defer close(p.dead)
	sc := bufio.NewScanner(p.conn)
	for sc.Scan() {
		var r mpvResponse
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.Event != "" || r.RequestID == 0 {
			continue // events and junk
		}
		p.mu.Lock()
		ch := p.waiting[r.RequestID]
		delete(p.waiting, r.RequestID)
		p.mu.Unlock()
		if ch != nil {
			ch <- r
		}
	}
}

// request sends one command and waits for mpv's answer.
func (p *mpvPlayer) request(args ...any) (json.RawMessage, error) {
	ch := make(chan mpvResponse, 1)
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	p.waiting[id] = ch
	line, err := json.Marshal(map[string]any{"command": args, "request_id": id})
	if err == nil {
		_, err = p.conn.Write(append(line, '\n'))
	}
	if err != nil {
		delete(p.waiting, id)
		p.mu.Unlock()
		return nil, err
	}
	p.mu.Unlock()

	select {
	case r := <-ch:
		if r.Error != "success" {
			return nil, fmt.Errorf("mpv %v: %s", args[0], r.Error)
		}
		return r.Data, nil
	case <-p.dead:
		return nil, errors.New("mpv connection closed")
	case <-time.After(mpvTimeout):
		p.mu.Lock()
		delete(p.waiting, id)
		p.mu.Unlock()
		return nil, fmt.Errorf("mpv %v: no reply", args[0])
	}
}

// Position is mpv's current playback position.
func (p *mpvPlayer) Position() (time.Duration, error) {
	data, err := p.request("get_property", "time-pos")
	if err != nil {
		return 0, err
	}
	var sec float64
	if err := json.Unmarshal(data, &sec); err != nil {
		return 0, err
	}
	return time.Duration(sec * float64(time.Second)), nil
}

func (p *mpvPlayer) SetPaused(paused bool) error {
	_, err := p.request("set_property", "pause", paused)
	return err
}

// Seek jumps to pos exactly. A plain "absolute" seek snaps to the nearest
// keyframe, which can be seconds off and would break sync.
func (p *mpvPlayer) Seek(pos time.Duration) error {
	_, err := p.request("seek", pos.Seconds(), "absolute+exact")
	return err
}

func (p *mpvPlayer) SetSpeed(rate float64) error {
	_, err := p.request("set_property", "speed", rate)
	return err
}

// Done is closed when mpv goes away, e.g. the user closed its window.
func (p *mpvPlayer) Done() <-chan struct{} { return p.dead }

// Close quits mpv (if we started it) and cleans up the socket.
func (p *mpvPlayer) Close() error {
	if p.cmd != nil {
		p.request("quit") // best effort; mpv may already be gone
	}
	err := p.conn.Close()
	if p.cmd != nil {
		done := make(chan struct{})
		go func() { p.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			p.cmd.Process.Kill()
			<-done
		}
	}
	if p.sock != "" {
		os.Remove(p.sock)
	}
	return err
}
