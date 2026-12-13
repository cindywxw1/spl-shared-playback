package main

// Disconnect/reconnect for the demo: a Transport that can be cut.

import (
	"sync/atomic"

	"p3/spl"
)

// cuttable wraps a Transport so the demo can fake a network cut: while cut,
// every message in or out is silently dropped, as if the cable were pulled.
// SPL can't tell this apart from a real partition.
type cuttable struct {
	spl.Transport // Close passes straight through
	cut           atomic.Bool
}

// Send drops msg while cut, the way the network would lose it.
func (c *cuttable) Send(to string, msg []byte) error {
	if c.cut.Load() {
		return nil
	}
	return c.Transport.Send(to, msg)
}

// Recv returns the next message that arrives while not cut. Messages that
// arrive while cut are thrown away, not saved for later.
func (c *cuttable) Recv() (string, []byte, error) {
	for {
		from, msg, err := c.Transport.Recv()
		if err != nil || !c.cut.Load() {
			return from, msg, err
		}
	}
}
