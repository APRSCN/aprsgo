package uplink

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"strings"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/network/sctpstream"
	"github.com/APRSCN/aprsgo/internal/security/trust"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

func prepareTransport(up config.UplinkConfig, cfg config.StaticConfig) ([]client.Option, error) {
	if up.Protocol == "sctp" {
		return []client.Option{client.WithDialContext(func(ctx context.Context, _, addr string) (net.Conn, error) {
			return sctpstream.Dial(ctx, addr, cfg.Server.UplinkBindV4, cfg.Server.UplinkBindV6)
		}), client.WithServerIDCheck(func(conn net.Conn, _ string) error {
			return sctpstream.Unordered(conn)
		})}, nil
	}
	if !up.TLS {
		return nil, nil
	}
	authority, err := trust.Load(up.CA, up.CRL)
	if err != nil {
		return nil, err
	}
	name := up.ServerName
	if name == "" {
		name = strings.Trim(up.Host, "[]")
	}
	t := &tls.Config{RootCAs: authority.Roots, ServerName: name, MinVersion: tls.VersionTLS12}
	if up.Cert != "" {
		pair, err := tls.LoadX509KeyPair(up.Cert, up.Key)
		if err != nil {
			return nil, err
		}
		t.Certificates = []tls.Certificate{pair}
	}
	var options []client.Option
	if cfg.DirectiveMode && authority.Roots != nil && up.ServerName == "" {
		// A private CA can authenticate a TrustedQSL callsign without a
		// DNS SAN. Always verify the chain, ServerAuth, CRL and callsign before
		// sending a login. Bind the resulting identity to the logresp as well.
		t.InsecureSkipVerify = true
		t.VerifyConnection = func(state tls.ConnectionState) error {
			if err := authority.Verify(state.PeerCertificates, x509.ExtKeyUsageServerAuth); err != nil {
				return err
			}
			if !aprsutils.ValidateCallsign(trust.Callsign(state.PeerCertificates[0])) {
				return trust.ErrIdentity
			}
			return nil
		}
		options = append(options, client.WithServerIDCheck(func(conn net.Conn, id string) error {
			secure, ok := conn.(*tls.Conn)
			if !ok {
				return trust.ErrNoCertificate
			}
			certs := secure.ConnectionState().PeerCertificates
			if len(certs) == 0 || !trust.Matches(certs[0], id) {
				return trust.ErrIdentity
			}
			return nil
		}))
	} else {
		t.VerifyConnection = func(state tls.ConnectionState) error {
			return authority.CheckRevocation(state.VerifiedChains)
		}
	}
	options = append(options, client.WithStreamTransport(func(ctx context.Context, raw net.Conn) (net.Conn, error) {
		conn := tls.Client(raw, t)
		if err := conn.HandshakeContext(ctx); err != nil {
			logger.L.Warn("TLS server cert validation failed or handshake interrupted", zap.String("host", up.Host), zap.Error(err))
			return nil, fmt.Errorf("TLS uplink handshake: %w", err)
		}
		return conn, nil
	}))
	return options, nil
}
