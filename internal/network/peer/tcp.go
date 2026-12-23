package peer

import (
	"io"
	"net"
	"strings"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/APRSCN/aprsgo/internal/wait"
	"github.com/APRSCN/aprsutils/wire"
	"go.uber.org/zap"
)

// TCP peer reconnect backoff bounds.
const (
	peerMinBackoff = 1 * time.Second
	peerMaxBackoff = 30 * time.Second
)

// addConn registers an open TCP connection for this peer.
func (p *remotePeer) addConn(c net.Conn) {
	p.connsMu.Lock()
	if p.conns == nil {
		p.conns = make(map[net.Conn]struct{})
	}
	p.conns[c] = struct{}{}
	p.connsMu.Unlock()
}

// removeConn unregisters a closed TCP connection.
func (p *remotePeer) removeConn(c net.Conn) {
	p.connsMu.Lock()
	delete(p.conns, c)
	p.connsMu.Unlock()
}

// writeAll writes raw to every open connection for this peer.
func (p *remotePeer) writeAll(raw []byte) {
	p.connsMu.Lock()
	conns := make([]net.Conn, 0, len(p.conns))
	for c := range p.conns {
		conns = append(conns, c)
	}
	p.connsMu.Unlock()
	if len(conns) == 0 {
		p.counters.AddDroppedPackets(1)
	}
	for _, c := range conns {
		err := c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		var n int
		if err == nil {
			n, err = c.Write(raw)
			if err == nil && n != len(raw) {
				err = io.ErrShortWrite
			}
		}
		p.recordWrite(n, err)
		if err != nil {
			_ = c.Close()
			p.removeConn(c)
		}
	}
}

// tcpAcceptLoop accepts inbound TCP peer connections, matching them to a
// configured peer by source IP.
func (m *groupManager) tcpAcceptLoop() {
	defer m.wg.Done()
	var retry wait.SocketBackoff
	for {
		conn, err := m.tcpLn.Accept()
		if err != nil {
			select {
			case <-m.stop:
				return
			default:
				logger.L.Debug("Peer TCP accept error", zap.Error(err))
			}
			if !retry.Wait(m.stop) {
				return
			}
			continue
		}
		retry.Reset()
		src := m.matchTCPPeer(conn.RemoteAddr())
		if src == nil {
			logger.L.Debug("Peer TCP connection from unknown source",
				zap.String("remote", conn.RemoteAddr().String()))
			_ = conn.Close()
			continue
		}
		if !m.registerConn(src, conn) {
			return
		}
		logger.L.Info("Core peer connected (inbound)",
			zap.String("peer", src.name), zap.String("remote", conn.RemoteAddr().String()))
		m.wg.Add(1)
		go m.tcpReadLoop(conn, src)
	}
}

// tcpDialLoop maintains an outbound TCP connection to a peer, reconnecting with
// exponential backoff when it drops.
func (m *groupManager) tcpDialLoop(p *remotePeer) {
	defer m.wg.Done()
	if err := upgrade.WaitActive(m.ctx); err != nil {
		return
	}
	backoff := peerMinBackoff
	for {
		select {
		case <-m.stop:
			return
		default:
		}

		p.connsMu.Lock()
		p.attempts++
		p.connsMu.Unlock()
		conn, err := m.dial(m.ctx, "tcp", p.tcpAddr)
		if err != nil {
			p.recordError(err)
			if !wait.SleepOrStop(m.stop, backoff) {
				return
			}
			backoff *= 2
			if backoff > peerMaxBackoff {
				backoff = peerMaxBackoff
			}
			continue
		}
		backoff = peerMinBackoff
		if !m.registerConn(p, conn) {
			return
		}
		logger.L.Info("Core peer connected (outbound)",
			zap.String("peer", p.name), zap.String("remote", p.tcpAddr))

		// Read on the outbound connection too (full-duplex); blocks until it
		// drops, then we reconnect.
		m.tcpReadConn(conn, p)

		select {
		case <-m.stop:
			return
		default:
		}
		if !wait.SleepOrStop(m.stop, peerMinBackoff) {
			return
		}
	}
}

// tcpReadLoop is the wg-tracked entry point for an accepted inbound connection.
func (m *groupManager) tcpReadLoop(conn net.Conn, src *remotePeer) {
	defer m.wg.Done()
	m.tcpReadConn(conn, src)
}

// tcpReadConn reads APRS lines from a TCP peer connection until it closes,
// injecting each into the stream. It unregisters and closes the connection on
// return.
func (m *groupManager) tcpReadConn(conn net.Conn, src *remotePeer) {
	defer func() {
		src.removeConn(conn)
		_ = conn.Close()
	}()
	r := wire.NewReader(conn, maxPeerDatagram)
	for {
		before := r.BytesRead()
		line, err := r.ReadLine(wire.MaxPacketLength)
		src.counters.AddReceivedBytes(r.BytesRead() - before)
		if err != nil {
			src.recordError(err)
			return
		}
		src.lastRX.Store(time.Now().UnixNano())
		line = strings.TrimSpace(strings.TrimRight(line, "\r\n"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m.injectFromPeer(line, src)
	}
}

// matchTCPPeer returns the TCP peer whose resolved IP matches the inbound
// connection's source IP, or nil. The source port is ephemeral and ignored.
func (m *groupManager) matchTCPPeer(remote net.Addr) *remotePeer {
	host, _, err := net.SplitHostPort(remote.String())
	if err != nil {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	for _, p := range m.peers {
		if p.tcp && p.ip != nil && p.ip.Equal(ip) {
			return p
		}
	}
	return nil
}
