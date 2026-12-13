// Command spl runs one member of an SPL watch party in a terminal.
//
// Start one per member, each with the same -peers and -leader:
//
//	go run ./cmd/spl -id m0 -leader m0 -peers m0=127.0.0.1:9000,m1=127.0.0.1:9001,m2=127.0.0.1:9002
//
// Add -video <file> to play a video in mpv; without it, a console player
// prints what SPL tells the player to do.
//
// Then type play, pause, seek <seconds>, status, members, disconnect,
// reconnect or quit. disconnect drops all of this member's network traffic
// until reconnect, to show a member falling out of sync and rejoining.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"p3/spl"
)

const (
	confirmWait = 2 * time.Second       // how long a command waits for a majority
	readyPoll   = 50 * time.Millisecond // how often waitReady checks the group
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "spl:", err)
		os.Exit(1)
	}
}

// ready reports whether commands typed now will go through: this member is
// SYNCED and so is a majority of the group. Members() on the leader only
// counts members that have acked recently, so this also covers the leader
// rejecting commands until its first rebroadcast is acked.
func ready(s spl.Session) (ok bool, synced, total int) {
	if _, _, st := s.Position(); st != spl.SYNCED {
		return false, 0, 0
	}
	m := s.Members()
	for _, st := range m {
		if st == spl.SYNCED {
			synced++
		}
	}
	return synced > len(m)/2, synced, len(m)
}

// waitReady blocks until ready, printing progress whenever the count of
// SYNCED members changes. It returns false if stop fires first (mpv closed).
// Lines typed meanwhile are not lost; they run once we are ready.
func waitReady(w *syncWriter, s spl.Session, stop <-chan struct{}) bool {
	t := time.NewTicker(readyPoll)
	defer t.Stop()
	last := -1
	for {
		ok, synced, total := ready(s)
		if ok {
			w.printf("ready: %d/%d members synced\n", synced, total)
			return true
		}
		if synced != last {
			w.printf("waiting for a majority to sync (%d/%d so far)...\n", synced, total)
			last = synced
		}
		select {
		case <-t.C:
		case <-stop:
			return false
		}
	}
}

// run parses flags, joins the group, and handles commands from in until
// quit or end of input.
func run(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("spl", flag.ContinueOnError)
	fs.SetOutput(out)
	id := fs.String("id", "", "this member's ID")
	leader := fs.String("leader", "", "the leader's ID")
	peersFlag := fs.String("peers", "", "every member as id=host:port, comma separated")
	tick := fs.Duration("tick", 0, "print the position this often (0 = never)")
	video := fs.String("video", "", "video file to play in mpv (default: console player)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	peers, err := parsePeers(*peersFlag)
	if err != nil {
		return err
	}
	if _, ok := peers[*id]; !ok {
		return fmt.Errorf("-id %q is not in -peers", *id)
	}
	if _, ok := peers[*leader]; !ok {
		return fmt.Errorf("-leader %q is not in -peers", *leader)
	}

	var hash string // empty without -video: no media check
	if *video != "" {
		if hash, err = mediaHash(*video); err != nil {
			return err
		}
	}

	w := &syncWriter{w: out}
	var player spl.Player = &consolePlayer{out: w, paused: true, rate: 1} // a video starts paused
	var mpvDone <-chan struct{}                                           // nil (never fires) without mpv
	if *video != "" {
		mp, err := startMpv(*video, *id)
		if err != nil {
			return err
		}
		defer mp.Close()
		player, mpvDone = mp, mp.Done()
	}

	trans, err := spl.NewUDPTransport(*id, peers)
	if err != nil {
		return err
	}
	link := &cuttable{Transport: trans}
	cfg := spl.Config{Leader: *leader, ID: *id, Peers: peers, MediaHash: hash}
	s, err := spl.Join(cfg, link, spl.NewRealClock())
	if errors.Is(err, spl.ErrMediaMismatch) {
		return fmt.Errorf("%s is not the same video as the leader's", *video)
	}
	if err != nil {
		trans.Close()
		return err
	}
	defer s.Leave()

	s.AttachPlayer(player)
	w.printf("joined as %s (leader %s), %d members\n", *id, *leader, len(peers))
	if !waitReady(w, s, mpvDone) {
		w.printf("mpv closed, leaving\n")
		return nil
	}

	if *tick > 0 {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			t := time.NewTicker(*tick)
			defer t.Stop()
			for {
				select {
				case <-t.C:
					printStatus(w, s)
				case <-stop:
					return
				}
			}
		}()
	}

	// Read stdin on its own goroutine so we can also stop when mpv closes.
	lines := make(chan string)
	readErr := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			lines <- sc.Text()
		}
		readErr <- sc.Err()
	}()

	for {
		select {
		case line := <-lines:
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if fields[0] == "quit" {
				return nil
			}
			handle(w, s, link, fields)
		case err := <-readErr:
			return err
		case <-mpvDone:
			w.printf("mpv closed, leaving\n")
			return nil
		}
	}
}

// handle runs one typed command.
func handle(w *syncWriter, s spl.Session, link *cuttable, f []string) {
	switch f[0] {
	case "play":
		submit(w, s, "play", s.Play)
	case "pause":
		submit(w, s, "pause", s.Pause)
	case "seek":
		if len(f) != 2 {
			w.printf("usage: seek <seconds>\n")
			return
		}
		sec, err := strconv.ParseFloat(f[1], 64)
		if err != nil || sec < 0 {
			w.printf("seek: %q is not a number of seconds\n", f[1])
			return
		}
		pos := time.Duration(sec * float64(time.Second))
		submit(w, s, "seek", func() (uint64, error) { return s.Seek(pos) })
	case "status":
		printStatus(w, s)
	case "members":
		m := s.Members()
		ids := make([]string, 0, len(m))
		for id := range m {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			w.printf("  %s %s\n", id, statusName(m[id]))
		}
	case "disconnect":
		if link.cut.Swap(true) {
			w.printf("already disconnected\n")
			return
		}
		w.printf("disconnected: dropping all traffic until reconnect\n")
	case "reconnect":
		if !link.cut.Swap(false) {
			w.printf("not disconnected\n")
			return
		}
		w.printf("reconnected: should be SYNCED again within a few seconds\n")
	default:
		w.printf("commands: play, pause, seek <seconds>, status, members, disconnect, reconnect, quit\n")
	}
}

// submit sends a command and reports whether a majority confirmed it.
func submit(w *syncWriter, s spl.Session, name string, cmd func() (uint64, error)) {
	id, err := cmd()
	if errors.Is(err, spl.ErrNoMajority) {
		w.printf("%s: can't reach a majority yet, try again in a moment\n", name)
		return
	}
	if err != nil {
		w.printf("%s: %v\n", name, err)
		return
	}
	if err := s.WaitConfirmed(id, confirmWait); err != nil {
		w.printf("%s: not confirmed (%v)\n", name, err)
		return
	}
	w.printf("%s: confirmed\n", name)
}

// printStatus prints where the video should be and how sure we are.
func printStatus(w *syncWriter, s spl.Session) {
	pos, unc, st := s.Position()
	state := s.State()
	mode := "paused"
	if state.Playing {
		mode = "playing"
	}
	w.printf("  %s %s at %s (±%s) version %d.%d\n",
		statusName(st), mode, fmtPos(pos), unc.Round(time.Millisecond), state.Epoch, state.Seq)
}

// parsePeers turns "m0=host:port,m1=host:port" into a map.
func parsePeers(s string) (map[string]string, error) {
	peers := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, addr, ok := strings.Cut(part, "=")
		if !ok || id == "" || addr == "" {
			return nil, fmt.Errorf("bad -peers entry %q, want id=host:port", part)
		}
		if _, dup := peers[id]; dup {
			return nil, fmt.Errorf("-peers lists %s twice", id)
		}
		peers[id] = addr
	}
	if len(peers) == 0 {
		return nil, errors.New("-peers is empty")
	}
	return peers, nil
}

func statusName(st spl.Status) string {
	switch st {
	case spl.SYNCED:
		return "SYNCED"
	case spl.RESYNCING:
		return "RESYNCING"
	default:
		return "DISCONNECTED"
	}
}

// fmtPos prints a video position as m:ss.mmm.
func fmtPos(d time.Duration) string {
	ms := d.Milliseconds()
	return fmt.Sprintf("%d:%02d.%03d", ms/60000, ms/1000%60, ms%1000)
}

// syncWriter lets the command loop, the ticker and the player print
// without interleaving lines.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *syncWriter) printf(format string, a ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Fprintf(w.w, format, a...)
}

// consolePlayer stands in for mpv until I13: it tracks a position like a
// real player and prints each call SPL makes, so you can see every member
// apply a command at the same moment.
type consolePlayer struct {
	out *syncWriter

	mu        sync.Mutex
	paused    bool
	rate      float64
	anchorPos time.Duration
	anchorAt  time.Time
}

func (p *consolePlayer) Position() (time.Duration, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.posLocked(), nil
}

func (p *consolePlayer) posLocked() time.Duration {
	if p.paused || p.anchorAt.IsZero() {
		return p.anchorPos
	}
	return p.anchorPos + time.Duration(float64(time.Since(p.anchorAt))*p.rate)
}

func (p *consolePlayer) SetPaused(paused bool) error {
	p.mu.Lock()
	p.anchorPos, p.anchorAt = p.posLocked(), time.Now()
	changed := p.paused != paused
	p.paused = paused
	p.mu.Unlock()
	if changed {
		word := "play"
		if paused {
			word = "pause"
		}
		p.out.printf("[player %s] %s\n", stamp(), word)
	}
	return nil
}

func (p *consolePlayer) Seek(pos time.Duration) error {
	p.mu.Lock()
	p.anchorPos, p.anchorAt = pos, time.Now()
	p.mu.Unlock()
	p.out.printf("[player %s] seek %s\n", stamp(), fmtPos(pos))
	return nil
}

func (p *consolePlayer) SetSpeed(rate float64) error {
	p.mu.Lock()
	p.anchorPos, p.anchorAt = p.posLocked(), time.Now()
	changed := p.rate != rate
	p.rate = rate
	p.mu.Unlock()
	if changed && rate != 1 {
		p.out.printf("[player %s] speed %.2fx\n", stamp(), rate)
	}
	return nil
}

// stamp is the wall-clock time to the millisecond, for comparing terminals.
func stamp() string { return time.Now().Format("15:04:05.000") }
