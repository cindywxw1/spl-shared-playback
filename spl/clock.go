package spl

// Real Clock: the system clock used outside the test harness.

import "time"

// realClock is the real Clock (lol). Now starts from wall-clock time so members on
// different machines begin close together, then advances on Go's monotonic
// clock so NTP or manual clock changes can't make it jump.
type realClock struct {
	base  time.Duration // wall time at creation
	start time.Time     // carries a monotonic reading
}

// NewRealClock returns a Clock backed by the system clock.
func NewRealClock() Clock {
	now := time.Now()
	return &realClock{base: time.Duration(now.UnixNano()), start: now}
}

func (c *realClock) Now() time.Duration {
	return c.base + time.Since(c.start)
}

func (c *realClock) After(d time.Duration) <-chan struct{} {
	ch := make(chan struct{})
	time.AfterFunc(d, func() { close(ch) })
	return ch
}
