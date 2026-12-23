package dataplane

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"
)

// ClockWarnings limits time-offset messages to one per minute per link.
type ClockWarnings struct{ last atomic.Int64 }

// For binds a diagnostic to the authenticated link identity.
func (w *ClockWarnings) For(link string) func(string, float64, bool) {
	return func(direction string, seconds float64, drop bool) {
		now := time.Now().Unix()
		prev := w.last.Load()
		if now-prev < 60 || !w.last.CompareAndSwap(prev, now) {
			return
		}
		message := fmt.Sprintf("IS2 received time %.3f seconds in the %s", seconds, direction)
		if drop {
			message += ", dropping such packets"
		}
		logger.L.Warn(message, zap.String("link", link))
	}
}
