package wait

import "time"

// SocketBackoff limits retries after consecutive socket errors. Its zero
// value is ready for use by one accept or read loop.
type SocketBackoff struct {
	delay time.Duration
}

// Wait doubles the retry delay from 5 ms up to one second. It returns false
// as soon as the socket owner requests shutdown.
func (b *SocketBackoff) Wait(stop <-chan struct{}) bool {
	b.delay = min(time.Second, max(5*time.Millisecond, 2*b.delay))
	return SleepOrStop(stop, b.delay)
}

// Reset starts the next failure sequence at the minimum delay.
func (b *SocketBackoff) Reset() { b.delay = 0 }
