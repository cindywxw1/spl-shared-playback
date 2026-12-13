package main

// The demo's disconnect/reconnect: a cut transport drops sends and receives.

import (
	"reflect"
	"testing"
)

// listTransport hands out msgs in order, calling onRecv just before each
// one is returned, and records what was sent.
type listTransport struct {
	msgs   []string
	onRecv func(msg string)
	sent   []string
}

func (l *listTransport) Send(to string, msg []byte) error {
	l.sent = append(l.sent, string(msg))
	return nil
}

func (l *listTransport) Recv() (string, []byte, error) {
	m := l.msgs[0]
	l.msgs = l.msgs[1:]
	l.onRecv(m)
	return "peer", []byte(m), nil
}

func (l *listTransport) Close() error { return nil }

func TestCuttableSend(t *testing.T) {
	inner := &listTransport{}
	c := &cuttable{Transport: inner}
	c.cut.Store(true)
	c.Send("peer", []byte("lost"))
	c.cut.Store(false)
	c.Send("peer", []byte("kept"))
	if want := []string{"kept"}; !reflect.DeepEqual(inner.sent, want) {
		t.Errorf("sent = %q, want %q", inner.sent, want)
	}
}

func TestCuttableRecv(t *testing.T) {
	inner := &listTransport{msgs: []string{"lost 1", "lost 2", "kept"}}
	c := &cuttable{Transport: inner}
	c.cut.Store(true)
	inner.onRecv = func(m string) {
		if m == "kept" {
			c.cut.Store(false) // reconnect just as the third message arrives
		}
	}
	_, msg, err := c.Recv()
	if err != nil || string(msg) != "kept" {
		t.Errorf("Recv = %q, %v; want \"kept\" (the two sent while cut are dropped)", msg, err)
	}
}
