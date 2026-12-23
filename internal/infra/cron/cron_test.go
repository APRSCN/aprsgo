package cron

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSweeperReloadKeepsOneWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int64
		w := start(time.Minute, func() { calls.Add(1) })
		synctest.Wait()
		time.Sleep(45 * time.Second)
		w.interval <- time.Minute
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if n := calls.Load(); n != 1 {
			t.Fatalf("unchanged reload delayed cleanup, got %d sweeps", n)
		}
		w.interval <- 5 * time.Second
		time.Sleep(11 * time.Second)
		synctest.Wait()
		close(w.stop)
		<-w.done
		time.Sleep(time.Hour)
		if n := calls.Load(); n != 3 {
			t.Fatalf("expected exactly three calls, got %d", n)
		}
	})
}
