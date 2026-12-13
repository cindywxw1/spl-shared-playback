package spltest

// Fake network: per-link delay, loss, duplication, partitions and
// restarts, used by the test harness.

import (
	"errors"
	"maps"
	"math/rand"
	"sync"
	"time"

	"p3/spl"
)

var _ spl.Transport = (*endpoint)(nil)

type packet struct {
	from string
	b    []byte
}

// Network is a fake in-process network connecting a fixed set of members.
type Network struct {
	mu       sync.Mutex
	rng      *rand.Rand // seeded
	minDelay time.Duration
	maxDelay time.Duration

	loss  float64        // probability a message is dropped (0 to 1)
	dup   float64        // probability a message is delivered twice (0 to 1)
	group map[string]int // partition group per member; missing means group 0

	endpoints map[string]*endpoint // current endpoint of each member; Restart replaces one
	sent      map[string]int       // messages each member has sent, whether or not they arrived
}

// endpoint is one member's view of the Network.
type endpoint struct {
	id       string
	net      *Network
	inbox    chan packet
	closed   chan struct{}
	mu       sync.Mutex
	isClosed bool
}

// NewNetwork makes a network for the given member IDs.
func NewNetwork(ids []string) *Network {
	n := &Network{
		rng:       rand.New(rand.NewSource(1)), // fixed seed s o runs are replayable
		endpoints: make(map[string]*endpoint),
		group:     make(map[string]int),
		sent:      make(map[string]int),
	}
	for _, id := range ids {
		n.endpoints[id] = newEndpoint(id, n)
	}
	return n
}

func newEndpoint(id string, n *Network) *endpoint {
	return &endpoint{
		id:     id,
		net:    n,
		inbox:  make(chan packet, 1024),
		closed: make(chan struct{}),
	}
}

// endpoint returns member id's current endpoint.
func (n *Network) endpoint(id string) (*endpoint, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	e, ok := n.endpoints[id]
	return e, ok
}

// Sent returns how many messages each member has sent so far. It counts
// sends, so loss, duplication and partitions do not change it.
func (n *Network) Sent() map[string]int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return maps.Clone(n.sent)
}

// countSend records one message sent by member id.
func (n *Network) countSend(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent[id]++
}

// Restart gives member id a fresh endpoint after its old one closed, as if
// its process restarted on the same address. Messages still in flight reach
// the new endpoint, like UDP to a reused port; unread ones are lost.
func (n *Network) Restart(id string) spl.Transport {
	n.mu.Lock()
	defer n.mu.Unlock()
	e := newEndpoint(id, n)
	n.endpoints[id] = e
	return e
}

// Transport returns the Transport that member id passes to spl.Join.
func (n *Network) Transport(id string) spl.Transport {
	e, ok := n.endpoint(id)
	if !ok {
		return nil
	}
	return e
}

// SetDelay makes every message take a random time between min and max.
func (n *Network) SetDelay(min, max time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.minDelay, n.maxDelay = min, max
}

// sets probability of a msg being dropped
func (n *Network) SetLoss(p float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.loss = p
}

// sets probability of a msg being sent tiwce
func (n *Network) SetDuplicate(p float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.dup = p
}

// SetSeed restarts the RNG, so a failing run can be tried again.
func (n *Network) SetSeed(seed int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rng = rand.New(rand.NewSource(seed))
}

// Partition splits the network into the given groups. Members in
// different groups cannot reach each other.
func (n *Network) Partition(groups ...[]string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.group = make(map[string]int)
	for i, g := range groups {
		for _, id := range g {
			n.group[id] = i + 1 // 0 is group of everyone unlisted
		}
	}
}

// Heal removes any partition, so every member can reach every other member.
func (n *Network) Heal() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.group = make(map[string]int)
}

// NEW: blocked reports whether a partition currently separates from and to.
func (n *Network) blocked(from, to string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.group[from] != n.group[to]
}

// delay picks a random delay for one message.
func (n *Network) pickDelay() time.Duration {
	if n.maxDelay <= n.minDelay {
		return n.minDelay
	}
	return n.minDelay + time.Duration(n.rng.Int63n(int64(n.maxDelay-n.minDelay)+1))
}

func (n *Network) plan() []time.Duration {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.rng.Float64() < n.loss {
		return nil
	}
	copies := 1
	if n.rng.Float64() < n.dup {
		copies = 2
	}
	delays := make([]time.Duration, copies)
	for i := range delays {
		delays[i] = n.pickDelay()
	}
	return delays
}

// deliver puts a packet in the inbox of member to.
func (n *Network) deliver(from, to string, b []byte) {
	if n.blocked(from, to) {
		return
	}
	dst, _ := n.endpoint(to) // looked up now: to may have restarted since the send
	select {
	case <-dst.closed:
		return // destination has left: drop
	default:
	}
	select {
	case dst.inbox <- packet{from, b}:
	default: // inbox full: drop, like a real network
	}
}

// Send queues msg for delivery to member to.
func (e *endpoint) Send(to string, msg []byte) error {
	select {
	case <-e.closed:
		return errors.New("fakenet: endpoint closed")
	default:
	}
	if _, ok := e.net.endpoint(to); !ok {
		return errors.New("fakenet: unknown member " + to)
	}
	e.net.countSend(e.id)
	b := append([]byte(nil), msg...) // copy, so the sender can reuse its buffer
	for _, d := range e.net.plan() {
		if d > 0 {
			time.AfterFunc(d, func() { e.net.deliver(e.id, to, b) })
		} else {
			e.net.deliver(e.id, to, b)
		}
	}
	return nil
}

// Recv blocks until a message arrives for this member.
func (e *endpoint) Recv() (from string, msg []byte, err error) {
	select {
	case p := <-e.inbox:
		return p.from, p.b, nil
	case <-e.closed:
		return "", nil, errors.New("fakenet: closed")
	}
}

// Close disconnects this member and unblocks Recv.
func (e *endpoint) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isClosed {
		e.isClosed = true
		close(e.closed)
	}
	return nil
}
