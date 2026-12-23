package listener

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/APRSCN/aprsgo/internal/wait"
	"go.uber.org/zap"
)

// maxUDPDatagram is the maximum UDP submit datagram size we accept. APRS
// packets are short; this bounds memory per read.
const maxUDPDatagram = 2048

// udpServer owns a UDP listener used either for authenticated submission or
// as the source socket for TCP-associated downstream feeds.
type udpServer struct {
	conn        *upgrade.UDPConn
	owner       atomic.Pointer[listenerPort]
	lifecycleMu sync.Mutex
	stopOnce    sync.Once
	started     bool
	stop        chan struct{}
	wg          sync.WaitGroup
	stats       metrics.Counters
	feedMu      sync.Mutex
	feeds       map[*clientSession]struct{}
	writeMu     sync.Mutex
}

// newUDPServer creates the UDP transport for a listener.
func newUDPServer(owner *listenerPort) *udpServer {
	s := &udpServer{stop: make(chan struct{}), feeds: make(map[*clientSession]struct{})}
	s.owner.Store(owner)
	return s
}

func (s *udpServer) bind(addr string) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	select {
	case <-s.stop:
		return net.ErrClosed
	default:
	}
	if s.conn != nil {
		return errors.New("server already bound")
	}
	var err error
	s.conn, err = upgrade.ListenUDP(addr)
	return err
}

func (s *udpServer) start() {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	select {
	case <-s.stop:
		return
	default:
	}
	if s.started || s.conn == nil {
		return
	}
	s.started = true
	s.wg.Add(2)
	go s.serve()
	go s.updateStats()
}

// Start binds and starts receiving datagrams.
func (s *udpServer) Start(addr string) error {
	if err := s.bind(addr); err != nil {
		return err
	}
	s.start()
	return nil
}

// Stop closes the socket and joins the receive and statistics workers.
func (s *udpServer) Stop() {
	s.stopOnce.Do(func() {
		s.lifecycleMu.Lock()
		defer s.lifecycleMu.Unlock()
		close(s.stop)
		if s.conn != nil {
			_ = s.conn.Close()
		}
	})
	s.closeFeeds()
	s.wg.Wait()
}

// serve reads and processes datagrams until stopped.
func (s *udpServer) serve() {
	defer s.wg.Done()
	buf := make([]byte, maxUDPDatagram+1)
	var retry wait.SocketBackoff
	for {
		n, remote, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.stop:
				return
			default:
				logger.L.Debug("UDP submit read error", zap.Error(err))
			}
			if !retry.Wait(s.stop) {
				return
			}
			continue
		}
		retry.Reset()
		s.stats.AddReceivedBytes(uint64(n))
		if n > maxUDPDatagram {
			s.stats.AddReceivedErrors(1)
			continue
		}
		s.handleDatagram(string(buf[:n]), remote)
	}
}

// updateStats republishes a statistics snapshot to the listener entry once a
// second, mirroring the TCP server so the status page shows non-zero UDP
// submit counters. The rates inside the snapshot are averages over
// metrics.RateWindow, recomputed when a window closes.
func (s *udpServer) updateStats() {
	defer s.wg.Done()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			s.stats.UpdateRates()
			if l := s.owner.Load(); l != nil {
				l.SetStats(s.stats.Snapshot())
			}
		}
	}
}

// handleDatagram parses one datagram's envelope and submits its packets.
func (s *udpServer) handleDatagram(payload string, remote *net.UDPAddr) {
	if l := s.owner.Load(); l == nil || l.Type != "udpsubmit" {
		return
	}
	// Access-control: drop datagrams from addresses the ACL rejects.
	if l := s.owner.Load(); l != nil && !l.acl.AllowAddr(remote.AddrPort().Addr()) {
		logger.L.Debug("UDP submit rejected by ACL", zap.String("remote", remote.String()))
		return
	}

	call, verified, packets, ok := parseSubmitEnvelope(payload)
	if !ok {
		logger.L.Debug("UDP submit: missing/invalid login envelope",
			zap.String("remote", remote.String()))
		s.bumpStats(0, 0, 1)
		return
	}
	if !verified {
		// Unverified UDP submit is rejected (no qAX path for connectionless).
		logger.L.Debug("UDP submit: unverified login",
			zap.String("remote", remote.String()),
			zap.String("callsign", call))
		s.bumpStats(0, 0, 1)
		return
	}

	for _, pkt := range packets {
		if err := processSubmit(call, true, pkt, SubmitUDP, remote.AddrPort().Addr()); err != nil {
			switch {
			case errors.Is(err, ErrSubmitDuplicate):
				s.bumpStats(1, 1, 0)
			case errors.Is(err, ErrSubmitQDrop):
				s.stats.AddReceivedQDrop(1)
				s.bumpStats(1, 0, 0)
			default:
				s.bumpStats(1, 0, 1)
			}
			continue
		}
		s.bumpStats(1, 0, 0)
	}
}

// bumpStats updates the UDP submit cumulative counters (atomic). The derived
// per-second rates and the published snapshot are refreshed once a second by
// updateStats.
func (s *udpServer) bumpStats(received, dups, errs uint64) {
	s.stats.AddReceivedPackets(received)
	s.stats.AddReceivedDups(dups)
	s.stats.AddReceivedErrors(errs)
}
