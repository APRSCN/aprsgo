package listener

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"

	"github.com/APRSCN/aprsgo/internal/security/trust"
	"github.com/APRSCN/aprsutils"
)

// rootCall returns the callsign with any SSID suffix removed, upper-cased and
// trimmed, for case-insensitive comparison.
func rootCall(s string) string {
	s = strings.TrimSpace(s)
	if !aprsutils.ValidateCallsign(s) {
		return ""
	}
	s = strings.ToUpper(s)
	if i := strings.IndexByte(s, '-'); i >= 0 {
		s = s[:i]
	}
	return s
}

// authenticateCertificate is called with the session lock held before any
// login state or packet subscription can be used to authorise traffic.
func (c *clientSession) authenticateCertificate(call string) (bool, error) {
	l := c.listenerConfig
	if l == nil || !l.requireCert {
		return verifiedByCert(c.conn, call), nil
	}
	conn, ok := c.conn.(*tls.Conn)
	if !ok || l.authority == nil {
		return false, trust.ErrNoCertificate
	}
	chain := conn.ConnectionState().PeerCertificates
	if err := l.authority.Verify(chain, x509.ExtKeyUsageClientAuth); err != nil {
		return false, err
	}
	if !trust.Matches(chain[0], call) {
		return false, trust.ErrIdentity
	}
	return true, nil
}

func certificateRefusal(err error) string {
	const failed = "Client certificate authentication failed: "
	const rejected = "Client certificate not accepted: "
	switch {
	case errors.Is(err, trust.ErrNoCertificate):
		return failed + "Peer did not present a certificate"
	case errors.Is(err, trust.ErrIdentity):
		return failed + "Certificate callsign does not match login username"
	case errors.Is(err, trust.ErrRevoked):
		return rejected + trust.ErrRevoked.Error()
	case errors.Is(err, trust.ErrMissingCRL):
		return rejected + trust.ErrMissingCRL.Error()
	default:
		return rejected + "certificate verification failed"
	}
}

// verifiedByCert reports whether the connection is a TLS connection presenting
// a verified client certificate whose callsign matches the login callsign
// (ignoring SSID and case). It returns false for non-TLS connections or when no
// verified certificate was supplied.
func verifiedByCert(conn net.Conn, loginCall string) bool {
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		return false
	}
	st := tlsConn.ConnectionState()
	// VerifiedChains is non-empty only when the presented certificate chained
	// to a configured client CA and passed verification during the handshake.
	if len(st.VerifiedChains) == 0 || len(st.PeerCertificates) == 0 {
		return false
	}
	want := rootCall(loginCall)
	if want == "" {
		return false
	}
	return rootCall(trust.CallsignOrCommonName(st.PeerCertificates[0])) == want
}
