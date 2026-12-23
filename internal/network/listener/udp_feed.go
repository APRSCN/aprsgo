package listener

import (
	"io"
	"net"
	"net/netip"
	"time"
)

// attachUDP runs under c.mu. The target IP comes only from the TCP connection;
// a login may choose its port but cannot nominate a different destination host.
func (c *clientSession) attachUDP(port uint16) bool {
	if tcpConnOf(c.conn) == nil {
		return false
	}
	local, ok := c.conn.LocalAddr().(*net.TCPAddr)
	if !ok {
		return false
	}
	remote, ok := c.conn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return false
	}
	for _, l := range snapshotListeners() {
		if l.udpServer == nil {
			continue
		}
		s := l.udpServer
		s.feedMu.Lock()
		if s.feedAvailable(local, remote) {
			s.feeds[c] = struct{}{}
			s.owner.Load().setOnlineClient(len(s.feeds))
			c.udpFeed = s
			c.udpDestination = netip.AddrPortFrom(remote.AddrPort().Addr(), port)
			s.feedMu.Unlock()
			return true
		}
		s.feedMu.Unlock()
	}
	return false
}

func (s *udpServer) feedAvailable(local, remote *net.TCPAddr) bool {
	select {
	case <-s.stop:
		return false
	default:
	}
	l := s.owner.Load()
	if l == nil || l.Type == "udpsubmit" || s.conn == nil || !l.acl.AllowAddr(remote.AddrPort().Addr()) {
		return false
	}
	addr := s.conn.LocalAddr().(*net.UDPAddr)
	if addr.Port != local.Port {
		return false
	}
	if !addr.IP.IsUnspecified() {
		return addr.IP.Equal(local.IP)
	}
	// An IPv4 wildcard cannot send to an IPv6 client. The IPv6 wildcard
	// created with network "udp" also supports mapped IPv4 destinations.
	return addr.IP.To4() == nil || local.IP.To4() != nil
}

func (s *udpServer) detach(c *clientSession) {
	s.feedMu.Lock()
	delete(s.feeds, c)
	if l := s.owner.Load(); l != nil {
		l.setOnlineClient(len(s.feeds))
	}
	s.feedMu.Unlock()
}

func (s *udpServer) closeFeeds() {
	s.feedMu.Lock()
	clients := make([]*clientSession, 0, len(s.feeds))
	for c := range s.feeds {
		clients = append(clients, c)
	}
	s.feedMu.Unlock()
	for _, c := range clients {
		c.Close()
	}
}

func (s *udpServer) sendPacket(c *clientSession, target netip.AddrPort, packet []byte) (int, error) {
	// Write deadlines belong to the shared socket, so writes use one owner.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.stop:
		return 0, net.ErrClosed
	default:
	}
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	if err := s.conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return 0, err
	}
	n, err := s.conn.WriteToUDPAddrPort(packet, target)
	if err == nil && n != len(packet) {
		err = io.ErrShortWrite
	}
	return n, err
}

// setOwner publishes new listener metadata without resetting active feed counts.
func (s *udpServer) setOwner(l *listenerPort) {
	s.feedMu.Lock()
	defer s.feedMu.Unlock()
	if previous := s.owner.Load(); previous != nil {
		l.peakClient.Store(previous.peakClient.Load())
	}
	l.setOnlineClient(len(s.feeds))
	l.SetStats(s.stats.Snapshot())
	s.owner.Store(l)
}
