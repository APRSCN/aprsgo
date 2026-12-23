package listener

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/APRSCN/aprsgo/internal/wait"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

// tcpServer owns a listening stream socket and its accepted sessions.
type tcpServer struct {
	connects atomic.Uint64
	listener net.Listener
	clients  map[*clientSession]bool
	mu       sync.RWMutex
	stopChan chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	mode        client.Mode
	owner       atomic.Pointer[listenerPort]
	lifecycleMu sync.Mutex
	started     bool
	listenFn    func(addr string) (net.Listener, error) // listener factory (TCP by default)

	stats *metrics.Counters
}

func newTCPServer(mode client.Mode, owner *listenerPort) *tcpServer {
	s := &tcpServer{
		clients:  make(map[*clientSession]bool),
		stopChan: make(chan struct{}),
		mode:     mode,
		stats:    new(metrics.Counters),
		listenFn: func(addr string) (net.Listener, error) { return upgrade.ListenTCP(addr) },
	}
	s.owner.Store(owner)
	return s
}

// bind reserves a socket without accepting clients, so a failed reload can
// close all prepared resources without having exposed partial configuration.
func (s *tcpServer) bind(addr string) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	select {
	case <-s.stopChan:
		return net.ErrClosed
	default:
	}
	if s.listener != nil {
		return errors.New("server already bound")
	}
	var err error
	s.listener, err = s.listenFn(addr)
	return err
}

func (s *tcpServer) start() {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	select {
	case <-s.stopChan:
		return
	default:
	}
	if s.started || s.listener == nil {
		return
	}
	s.started = true
	s.wg.Add(2)
	go func() { defer s.wg.Done(); s.updateStats() }()
	go s.handleServer()
}

// Start binds and starts accepting clients.
func (s *tcpServer) Start(addr string) error {
	if err := s.bind(addr); err != nil {
		return err
	}
	s.start()
	return nil
}

// Stop closes the listener and sessions, then joins all owned workers.
func (s *tcpServer) Stop() {
	s.stopOnce.Do(func() {
		s.lifecycleMu.Lock()
		close(s.stopChan)
		if s.listener != nil {
			_ = s.listener.Close()
		}
		s.lifecycleMu.Unlock()
		for _, c := range s.sessions() {
			c.Close()
		}
	})
	s.wg.Wait()
}

func (s *tcpServer) handleServer() {
	defer s.wg.Done()
	var retry wait.SocketBackoff
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.stopChan:
				return
			default:
				logger.L.Error("Error accepting incoming client connection", zap.Error(err))
			}
			if !retry.Wait(s.stopChan) {
				return
			}
			continue
		}
		retry.Reset()

		s.wg.Add(1)
		go s.handleClient(conn, s.owner.Load())
	}
}

// globalClients is the process-wide count of connected TCP clients, used to
// enforce the global max_clients cap.
var globalClients atomic.Int64

var (
	errServerFull = errors.New("global client limit reached")
	errPortFull   = errors.New("listener client limit reached")
)

// Reserve a slot before publishing the connection. Global exhaustion takes
// precedence when both limits are reached
func (s *tcpServer) register(c *clientSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stopChan:
		return net.ErrClosed
	default:
	}

	l := s.owner.Load()
	maximum := int64(config.SessionLimits().MaxClients)
	for {
		n := globalClients.Load()
		if maximum > 0 && n >= maximum {
			return errServerFull
		}
		if l != nil && l.maxClients > 0 && len(s.clients) >= l.maxClients {
			return errPortFull
		}
		if globalClients.CompareAndSwap(n, n+1) {
			break
		}
	}
	s.clients[c] = true
	s.connects.Add(1)
	if l != nil {
		l.setOnlineClient(len(s.clients))
	}
	return nil
}

// unregister removes a client from the server.
func (s *tcpServer) unregister(c *clientSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.clients[c]; ok {
		delete(s.clients, c)
		globalClients.Add(-1)
	}
	if l := s.owner.Load(); l != nil {
		l.setOnlineClient(len(s.clients))
	}
}

// ClientCount returns count of active clients
func (s *tcpServer) ClientCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.clients)
}

// sessions copies membership under the server lock; callers release it before
// taking session state locks or closing connections.
func (s *tcpServer) sessions() []*clientSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*clientSession, 0, len(s.clients))
	for c := range s.clients {
		out = append(out, c)
	}
	return out
}
