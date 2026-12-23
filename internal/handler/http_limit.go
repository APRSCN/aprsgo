package handler

import (
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
)

type httpLimit struct {
	history          counterHistory
	status           atomic.Pointer[statusReport]
	current, maximum atomic.Int64
	total, rejected  atomic.Uint64
}

// Overlapping status requests can share one immutable JSON document.
type statusReport struct {
	result func() ([]byte, error)
}

func (l *httpLimit) statusReport(render func() ([]byte, error)) *statusReport {
	for {
		if current := l.status.Load(); current != nil {
			return current
		}
		next := new(statusReport)
		next.result = sync.OnceValues(func() ([]byte, error) {
			// The next sequential request must see fresh link and client state
			defer l.status.CompareAndSwap(next, nil)
			return render()
		})
		if l.status.CompareAndSwap(nil, next) {
			return next
		}
	}
}

func (l *httpLimit) set(c config.StaticConfig) {
	// Do not join an older response across a visibility or operator change
	l.status.Store(nil)
	n := c.HTTPClientLimit()
	l.maximum.Store(int64(n))
	interval := time.Duration(c.Server.StatsInterval) * time.Second
	if interval == 0 {
		interval = time.Minute
	}
	l.history.configure(interval)
}

func (l *httpLimit) admit() bool {
	l.total.Add(1)
	for {
		current := l.current.Load()
		if current >= l.maximum.Load() {
			l.rejected.Add(1)
			return false
		}
		if l.current.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

type httpConn struct {
	net.Conn
	limit *httpLimit
	once  sync.Once
}

// Close releases the shared HTTP connection slot exactly once.
func (c *httpConn) Close() error {
	c.once.Do(func() { c.limit.current.Add(-1) })
	return c.Conn.Close()
}
