package listener

import (
	"crypto/tls"
	"net"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/security/trust"
)

// TCP keepalive parameters applied to accepted client sockets: start probing
// after the socket has been idle for keepAliveIdle, probe every
// keepAliveInterval, and drop the link after keepAliveCount failed probes.
const (
	keepAliveIdle     = 10 * time.Minute
	keepAliveInterval = 20 * time.Second
	keepAliveCount    = 3
)

// SetSCTP switches the server to listen on SCTP instead of TCP. Returns an
// error on platforms without SCTP support. Must be called before Start.
func (s *tcpServer) SetSCTP() error {
	if !sctpSupported() {
		return errSCTPUnsupported
	}
	s.listenFn = listenSCTP
	return nil
}

func (l *listenerPort) loadTLS(lc config.ListenerConfig) error {
	pair, err := tls.LoadX509KeyPair(lc.Cert, lc.Key)
	if err != nil {
		return err
	}
	authority, err := trust.Load(lc.ClientCA, lc.CRL)
	if err != nil {
		return err
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	if lc.RequireClientCert {
		// APRS clients expect a protocol refusal after the TLS handshake.
		// A login is admitted only after full chain and callsign verification.
		cfg.ClientCAs, cfg.ClientAuth = authority.Roots, tls.RequestClientCert
		cfg.SessionTicketsDisabled = true
		l.requireCert = true
	} else if lc.ClientCA != "" {
		cfg.ClientCAs, cfg.ClientAuth = authority.Roots, tls.VerifyClientCertIfGiven
		cfg.VerifyConnection = func(st tls.ConnectionState) error {
			if len(st.PeerCertificates) == 0 {
				return nil
			}
			return authority.CheckRevocation(st.VerifiedChains)
		}
	}
	l.authority, l.tlsConfig, l.hasCRL = authority, cfg, lc.CRL != ""
	return nil
}

// tcpConnOf returns the underlying *net.TCPConn for a connection, unwrapping a
// TLS wrapper if present. It returns nil for non-TCP transports (e.g. SCTP).
func tcpConnOf(conn net.Conn) *net.TCPConn {
	if tc, ok := conn.(*net.TCPConn); ok {
		return tc
	}
	if tlsConn, ok := conn.(*tls.Conn); ok {
		if tc, ok := tlsConn.NetConn().(*net.TCPConn); ok {
			return tc
		}
	}
	return nil
}

// applyKeepAlive enables TCP keepalive with the configured idle/interval/count
// so an idle but dead peer is detected and dropped by the OS. It is a no-op on
// transports that are not TCP.
func applyKeepAlive(conn net.Conn) {
	tc := tcpConnOf(conn)
	if tc == nil {
		return
	}
	_ = tc.SetKeepAliveConfig(net.KeepAliveConfig{
		Enable:   true,
		Idle:     keepAliveIdle,
		Interval: keepAliveInterval,
		Count:    keepAliveCount,
	})
}

// setNoDelay disables Nagle's algorithm so packets are written promptly; high
// queuing delay can otherwise push duplicates past the dedup window. No-op on
// non-TCP transports.
func setNoDelay(conn net.Conn) {
	if tc := tcpConnOf(conn); tc != nil {
		_ = tc.SetNoDelay(true)
	}
}
