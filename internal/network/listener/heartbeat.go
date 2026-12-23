package listener

import (
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/meta"
	"go.gh.ink/toolbox/xfmt"
	"go.uber.org/zap"
)

// startHeartbeat starts a heartbeat ticker that is completely managed within the closure
func (c *clientSession) startHeartbeat() {
	c.heartbeatMutex.Lock()
	defer c.heartbeatMutex.Unlock()

	// Don't start if already stopped
	if c.closed.Load() || c.heartbeatStopChan != nil {
		return
	}

	c.heartbeatStopChan = make(chan struct{})
	// Capture the channel locally so the goroutine never reads the (mutable)
	// struct field, which stopHeartbeat may nil out concurrently.
	stopCh := c.heartbeatStopChan
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		// Create ticker inside the goroutine
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				// Safely check if we should send heartbeat
				c.mu.Lock()
				shouldSend := c.conn != nil && (c.binary.Load() || time.Since(c.lastActive) >= 20*time.Second)
				c.mu.Unlock()

				if shouldSend {
					c.sendHeartbeat()
				}

			case <-stopCh:
				return
			}
		}
	}()
}

// stopHeartbeat stops the heartbeat goroutine
func (c *clientSession) stopHeartbeat() {
	c.heartbeatMutex.Lock()
	defer c.heartbeatMutex.Unlock()

	if c.heartbeatStopChan != nil {
		select {
		case <-c.heartbeatStopChan:
			// Already closed
		default:
			close(c.heartbeatStopChan)
		}
		c.heartbeatStopChan = nil
	}
}

// sendHeartbeat uses the same overflow policy as business output.
func (c *clientSession) sendHeartbeat() {
	if c.binary.Load() {
		_ = c.sendFrame(is2.Ping(pb.IS2KeepalivePing_REQUEST, c.probes.Start(time.Now()), nil))
		return
	}
	if err := c.Send(xfmt.Sprintf(
		"# %s-%s %s %s %s",
		meta.ENName, meta.Codename, meta.Version,
		time.Now().Format(time.RFC1123),
		config.ServerID(),
	)); err != nil {
		c.mu.Lock()
		callSign := c.callSign
		c.mu.Unlock()
		logger.L.Debug("Heartbeat enqueue failed",
			zap.String("callsign", callSign), zap.Error(err))
	}
}
