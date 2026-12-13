package spl

// UDP Transport: the real network used outside the test harness.

import (
	"errors"
	"fmt"
	"net"
)

const maxDatagram = 64 * 1024 // largest UDP payload we will read

// udpTransport is the real Transport: one UDP socket per member, used for
// both sending and receiving. Each datagram starts with the sender's ID so
// the receiver knows who it came from
type udpTransport struct {
	id    string
	conn  *net.UDPConn
	peers map[string]*net.UDPAddr // member ID -> resolved address
}

// NewUDPTransport listens on peers[id]'s port and can send to every peer.
func NewUDPTransport(id string, peers map[string]string) (Transport, error) {
	if len(id) == 0 || len(id) > 255 {
		return nil, fmt.Errorf("spl: member ID %q must be 1-255 bytes", id)
	}
	resolved := make(map[string]*net.UDPAddr, len(peers))
	for pid, addr := range peers {
		a, err := net.ResolveUDPAddr("udp", addr)
		if err != nil {
			return nil, fmt.Errorf("spl: peer %s address %q: %w", pid, addr, err)
		}
		resolved[pid] = a
	}
	me, ok := resolved[id]
	if !ok {
		return nil, fmt.Errorf("spl: %s is not in peers", id)
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: me.Port}) // all interfaces
	if err != nil {
		return nil, err
	}
	return &udpTransport{id: id, conn: conn, peers: resolved}, nil
}

// Send writes one datagram: [len(id)][id][msg]
// protocol handles loss.
func (t *udpTransport) Send(to string, msg []byte) error {
	addr, ok := t.peers[to]
	if !ok {
		return fmt.Errorf("spl: unknown peer %s", to)
	}
	frame := make([]byte, 0, 1+len(t.id)+len(msg))
	frame = append(frame, byte(len(t.id)))
	frame = append(frame, t.id...)
	frame = append(frame, msg...)
	_, err := t.conn.WriteToUDP(frame, addr)
	return err
}

// Recv blocks until a well-formed datagram from a known peer arrives.
// returns an error if the transport is closed bc recvLoop stops on any error
func (t *udpTransport) Recv() (string, []byte, error) {
	buf := make([]byte, maxDatagram)
	for {
		n, _, err := t.conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return "", nil, err
			}
			continue // transient error, e.g. ICMP unreachable from a dead peer
		}
		if n < 1 || n < 1+int(buf[0]) {
			continue // too short to hold its header
		}
		from := string(buf[1 : 1+buf[0]])
		if _, ok := t.peers[from]; !ok {
			continue // not a member of this group
		}
		msg := make([]byte, n-1-int(buf[0]))
		copy(msg, buf[1+buf[0]:n])
		return from, msg, nil
	}
}

// Close closes the socket which unblocks Recv.
func (t *udpTransport) Close() error {
	return t.conn.Close()
}
