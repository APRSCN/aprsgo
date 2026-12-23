package system

import (
	"sync"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"
)

func TestStopCancelsSamplerAndAllowsRestart(t *testing.T) {
	logger.L = zap.NewNop()
	for range 3 {
		Init()
		Init()
		done := make(chan struct{})
		go func() {
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(Stop)
			}
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("sampler did not stop on cancellation")
		}
	}
}
