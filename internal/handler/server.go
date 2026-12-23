package handler

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/gofiber/fiber/v3"
)

type httpRole uint8

const (
	statusPort httpRole = 1 << iota
	uploadPort
	combinedPort = statusPort | uploadPort
)

type binding struct {
	config.Endpoint
	role httpRole
}

func httpBindings(cfg config.StaticConfig) []binding {
	s := &cfg.Server
	if s.Status != (config.Endpoint{}) {
		return []binding{{s.Status, combinedPort}}
	}
	var result []binding
	for _, e := range s.HTTPStatus {
		result = append(result, binding{e, statusPort})
	}
	for _, e := range s.HTTPUpload {
		result = append(result, binding{e, uploadPort})
	}
	return result
}

// HTTPServer owns the HTTP listeners and a shared connection budget. A stopped
// or removed endpoint cannot report a spurious failure to the process owner.
type HTTPServer struct {
	sampleDone chan struct{}
	webFS      fs.FS
	mu         sync.Mutex
	ports      map[binding]*httpPort
	limit      httpLimit
	done       chan struct{}
	failed     sync.Once
	err        error
	closed     bool
}

type httpPort struct {
	app *fiber.App
	*readyListener
	role     atomic.Uint32
	stopping atomic.Bool
	done     chan struct{}
}

type readyListener struct {
	net.Listener
	limit         *httpLimit
	ready, active chan struct{}
	once          sync.Once
}

// Accept waits for activation and rejects excess connections before request
// parsing.
func (l *readyListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.ready) })
	<-l.active
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.limit.admit() {
			return &httpConn{Conn: conn, limit: l.limit}, nil
		}
		_ = conn.Close()
	}
}

func (s *HTTPServer) preparePort(b binding) (*httpPort, error) {
	addr := net.JoinHostPort(strings.Trim(b.Host, "[]"), strconv.Itoa(b.Port))
	ln, err := upgrade.ListenTCP(addr)
	if err != nil {
		return nil, fmt.Errorf("bind HTTP %s: %w", addr, err)
	}
	p := &httpPort{done: make(chan struct{}),
		readyListener: &readyListener{Listener: ln, limit: &s.limit, ready: make(chan struct{}), active: make(chan struct{})}}
	p.role.Store(uint32(b.role))
	p.app = applicationForRole(s.webFS, func() httpRole { return httpRole(p.role.Load()) }, &s.limit)
	var serveErr error
	go func() {
		defer close(p.done)
		defer ln.Close()
		serveErr = p.app.Listener(p.readyListener, fiber.ListenConfig{DisableStartupMessage: true})
		if !p.stopping.Load() {
			s.failed.Do(func() {
				s.err = fmt.Errorf("HTTP listener %s stopped: %v", addr, serveErr)
				close(s.done)
			})
		}
	}()
	select {
	case <-p.ready:
		return p, nil
	case <-p.done:
		return nil, fmt.Errorf("start HTTP %s: %v", addr, serveErr)
	}
}

// Run binds every configured endpoint before exposing any of them. An empty
// list keeps HTTP disabled until a subsequent configuration reload.
func Run(webFS fs.FS) (*HTTPServer, error) {
	s := &HTTPServer{webFS: webFS, done: make(chan struct{})}
	commit, _, err := s.PrepareReload(config.Get())
	if err != nil {
		return nil, err
	}
	commit()
	s.sampleDone = make(chan struct{})
	go s.sampleCounters()
	return s, nil
}

// PrepareReload holds new accept loops behind a gate until commit. Existing
// connections remain usable on unchanged endpoints. Call exactly one action.
func (s *HTTPServer) PrepareReload(cfg config.StaticConfig) (commit, rollback func(), err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, net.ErrClosed
	}
	next := make(map[binding]*httpPort)
	byEndpoint := make(map[config.Endpoint]*httpPort, len(s.ports))
	for b, p := range s.ports {
		byEndpoint[b.Endpoint] = p
	}
	var added []*httpPort
	rollback = func() {
		defer s.mu.Unlock()
		for _, p := range added {
			p.stopping.Store(true)
			_ = p.Close()
			close(p.active)
			<-p.done
		}
	}
	for _, b := range httpBindings(cfg) {
		p := byEndpoint[b.Endpoint]
		delete(byEndpoint, b.Endpoint)
		if p == nil {
			p, err = s.preparePort(b)
			if err != nil {
				rollback()
				return nil, nil, err
			}
			added = append(added, p)
		}
		next[b] = p
	}
	commit = func() {
		defer s.mu.Unlock()
		s.limit.set(cfg)
		for b, p := range next {
			p.role.Store(uint32(b.role))
		}
		for _, p := range added {
			close(p.active)
		}
		for _, p := range byEndpoint {
			_ = p.shutdown(5 * time.Second)
		}
		s.ports = next
	}
	return commit, rollback, nil
}

func (p *httpPort) shutdown(timeout time.Duration) error {
	p.stopping.Store(true)
	err := p.app.ShutdownWithTimeout(timeout)
	_ = p.Close()
	<-p.done
	return err
}

// Done closes on an unexpected serving failure or completed shutdown.
func (s *HTTPServer) Done() <-chan struct{} { return s.done }

// Err waits for Done and returns the first unexpected serving failure.
func (s *HTTPServer) Err() error { <-s.done; return s.err }

// Shutdown closes admission, drains HTTP requests and joins all port workers.
func (s *HTTPServer) Shutdown(timeout time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	errs := make([]error, 0, len(s.ports))
	until := time.Now().Add(timeout)
	for _, p := range s.ports {
		errs = append(errs, p.shutdown(max(time.Millisecond, time.Until(until))))
	}
	s.ports = nil
	s.failed.Do(func() { close(s.done) })
	<-s.sampleDone
	return errors.Join(errs...)
}
