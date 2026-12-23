package peer

import (
	"bytes"
	"net"
	"strings"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/wait"
	"go.uber.org/zap"
)

// maxPeerDatagram bounds the complete payload, including any line separators.
const maxPeerDatagram = 2048

// udpReceiveLoop reads datagrams and injects packets from recognised peers.
func (m *groupManager) udpReceiveLoop() {
	defer m.wg.Done()
	// One extra byte detects truncation before any contained line is injected.
	buf := make([]byte, maxPeerDatagram+1)
	var retry wait.SocketBackoff
	for {
		n, remote, err := m.udpConn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-m.stop:
				return
			default:
				logger.L.Debug("Peer UDP read error", zap.Error(err))
			}
			if !retry.Wait(m.stop) {
				return
			}
			continue
		}
		retry.Reset()
		src := m.matchUDPPeer(remote)
		if src == nil {
			logger.L.Debug("Peer datagram from unknown source", zap.String("remote", remote.String()))
			continue
		}
		src.counters.AddReceivedBytes(uint64(n))
		now := time.Now()
		if n > maxPeerDatagram {
			src.counters.AddReceivedErrors(1)
			continue
		}
		data := buf[:n]
		switch {
		case bytes.HasPrefix(data, []byte(is2.ControlPrefix)):
			m.control(src, string(data), now)
		case n != 0 && data[0] == is2.STX:
			m.receiveFrame(src, data, now)
		case src.acceptPlain():
			src.lastRX.Store(now.UnixNano())
			m.handlePayload(string(data), src)
		}
	}
}

// matchUDPPeer returns the UDP peer matching the remote address, or nil.
func (m *groupManager) matchUDPPeer(remote *net.UDPAddr) *remotePeer {
	for _, p := range m.peers {
		if !p.tcp && p.udpAddr.IP.Equal(remote.IP) && p.udpAddr.Port == remote.Port {
			return p
		}
	}
	return nil
}

// handlePayload processes one datagram (which may contain multiple lines) from
// a known UDP peer.
func (m *groupManager) handlePayload(payload string, src *remotePeer) {
	for _, line := range strings.Split(payload, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m.injectFromPeer(line, src)
	}
}
