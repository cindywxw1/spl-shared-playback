package spltest

// Virtual clock: a Clock with a fixed offset and drift from true time.

import (
	"time"

	"p3/spl"
)

var _ spl.Clock = (*VClock)(nil)
var harnessStart = time.Now() // real time

// VClock is a virtual clock with its own offset and drift from true time.
type VClock struct {
	start  time.Duration
	drift  float64
	offset time.Duration
}

// NewVClock makes a clock that starts offset away from true time and runs
// at (1 + drift) times true speed, e.g. drift = 200e-6 for 200 ppm fast.
func NewVClock(offset time.Duration, drift float64) *VClock {
	clk := &VClock{
		start:  TrueNow(),
		drift:  drift,
		offset: offset,
	}
	return clk
}

// Now returns this clock's local time.
func (c *VClock) Now() time.Duration {
	elapsed := TrueNow() - c.start
	t := c.offset + time.Duration(float64(elapsed)*(1+c.drift))
	return t
}

// After returns a channel that closes once d has passed on this clock.
func (c *VClock) After(d time.Duration) <-chan struct{} {
	ch := make(chan struct{})
	real := time.Duration(float64(d) / (1 + c.drift))
	time.AfterFunc(real, func() {
		close(ch)
	})
	return ch
}

// TrueNow returns the harness's true time, for logging and checking.
func TrueNow() time.Duration {
	return time.Since(harnessStart)
}
