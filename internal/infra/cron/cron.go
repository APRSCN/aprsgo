// Package cron runs the process-wide cache sweeper
package cron

import (
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
)

var (
	lifecycleMu sync.Mutex
	current     *sweeper
)

type sweeper struct {
	interval   chan time.Duration
	stop, done chan struct{}
}

func expiryInterval() time.Duration {
	if n := config.Get().Server.ExpiryInterval; n > 0 {
		return time.Duration(n) * time.Second
	}
	return 5 * time.Minute
}

// Init starts one sweeper for positions, duplicates and IGate history.
// An entry's own TTL still controls lookup visibility between sweeps
func Init() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	if current != nil {
		return
	}
	current = start(expiryInterval(), func() {
		historydb.Positions.Cleanup()
		dataplane.Default.Sweep()
	})
}

func start(interval time.Duration, sweep func()) *sweeper {
	w := &sweeper{interval: make(chan time.Duration), stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-w.stop:
				return
			case next := <-w.interval:
				if next != interval {
					interval = next
					ticker.Reset(interval)
				}
			case <-ticker.C:
				sweep()
			}
		}
	}()
	return w
}

// Reload applies the current expiry interval without starting another worker
func Reload() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	if current != nil {
		current.interval <- expiryInterval()
	}
}

// Stop joins the sweeper, including any in-progress cache maintenance
func Stop() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	if current != nil {
		close(current.stop)
		<-current.done
		current = nil
	}
}
