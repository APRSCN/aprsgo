// Package trust verifies APRS callsign certificates and local revocation lists.
package trust

import (
	"bytes"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/APRSCN/aprsutils"
)

var (
	// ErrRevoked indicates that a certificate appears on an applicable
	// revocation list.
	ErrRevoked = errors.New("certificate revoked")
	// ErrMissingCRL indicates that a complete, current set of revocation lists
	// is unavailable.
	ErrMissingCRL = errors.New("unable to get certificate CRL")
	// ErrNoCertificate indicates that the peer supplied no certificate for
	// authentication.
	ErrNoCertificate = errors.New("peer did not present a certificate")
	// ErrIdentity indicates that the certificate does not identify the login
	// callsign.
	ErrIdentity = errors.New("certificate callsign does not match login username")
	callOID     = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 12348, 1, 1}
)

// Callsign reads the TrustedQSL callsign. Ambiguous identities are rejected.
func Callsign(cert *x509.Certificate) string {
	return identity(cert, false)
}

// CallsignOrCommonName allows the native TLS listener to accept a legacy
// Common Name when the certificate has no TrustedQSL attribute.
func CallsignOrCommonName(cert *x509.Certificate) string {
	return identity(cert, true)
}

func identity(cert *x509.Certificate, fallback bool) string {
	if cert == nil {
		return ""
	}
	var call string
	var commonNames int
	for _, name := range cert.Subject.Names {
		if name.Type.Equal(asn1.ObjectIdentifier{2, 5, 4, 3}) {
			commonNames++
		}
		if !name.Type.Equal(callOID) {
			continue
		}
		value, ok := name.Value.(string)
		if !ok || call != "" || value == "" {
			return ""
		}
		call = value
	}
	if call == "" && fallback && commonNames <= 1 {
		call = cert.Subject.CommonName
	}
	if !aprsutils.ValidateCallsign(call) {
		return ""
	}
	return call
}

// Matches compares a callsign certificate with a station, ignoring the SSID.
func Matches(cert *x509.Certificate, login string) bool {
	if !aprsutils.ValidateCallsign(login) {
		return false
	}
	call, _, _ := strings.Cut(Callsign(cert), "-")
	station, _, _ := strings.Cut(login, "-")
	return station != "" && strings.EqualFold(call, station)
}

// Authority is an immutable snapshot of a CA bundle and its optional CRLs.
type Authority struct {
	Roots *x509.CertPool
	lists []*x509.RevocationList
}

// Load reads a private trust store. Empty paths use the system roots.
func Load(caFile, crlFile string) (*Authority, error) {
	a := new(Authority)
	if caFile == "" {
		if crlFile != "" {
			return nil, errors.New("tlscrl defined without tlsca")
		}
		return a, nil
	}
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	a.Roots = x509.NewCertPool()
	if !a.Roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("no certificates in %q", caFile)
	}
	if crlFile == "" {
		return a, nil
	}
	data, err := os.ReadFile(crlFile)
	if err != nil {
		return nil, err
	}
	for len(bytes.TrimSpace(data)) > 0 {
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "X509 CRL" {
			return nil, fmt.Errorf("invalid revocation list in %q", crlFile)
		}
		list, err := x509.ParseRevocationList(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse revocation list: %w", err)
		}
		for _, extension := range list.Extensions {
			// Only complete direct CRLs can establish non-revocation here
			if extension.Critical || extension.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 27}) || extension.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 28}) {
				return nil, errors.New("unsupported critical, delta or scoped CRL extension")
			}
		}
		for _, entry := range list.RevokedCertificateEntries {
			for _, extension := range entry.Extensions {
				if extension.Critical || extension.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 29}) {
					return nil, errors.New("unsupported critical or indirect CRL entry extension")
				}
			}
		}
		a.lists = append(a.lists, list)
		data = rest
	}
	if len(a.lists) == 0 {
		return nil, ErrMissingCRL
	}
	return a, nil
}

// Verify checks the chain, expiry, extended key usage and any configured CRLs.
// Callers must bind the verified leaf identity to the APRS login separately.
func (a *Authority) Verify(certs []*x509.Certificate, usage x509.ExtKeyUsage) error {
	if len(certs) == 0 {
		return ErrNoCertificate
	}
	if a.Roots == nil {
		return errors.New("callsign authentication requires a private CA")
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}
	chains, err := certs[0].Verify(x509.VerifyOptions{Roots: a.Roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{usage}})
	if err != nil {
		return err
	}
	return a.CheckRevocation(chains)
}

// CheckRevocation requires a current, issuer-signed list for each non-root
// certificate on a verified chain. The newest applicable list takes priority.
func (a *Authority) CheckRevocation(chains [][]*x509.Certificate) error {
	if len(a.lists) == 0 {
		return nil
	}
	now := time.Now()
	for _, chain := range chains {
		if len(chain) < 2 {
			continue
		}
		complete := true
		for i, cert := range chain[:len(chain)-1] {
			list := a.issuerList(chain[i+1], now)
			if list == nil {
				complete = false
				break
			}
			for _, entry := range list.RevokedCertificateEntries {
				if entry.SerialNumber.Cmp(cert.SerialNumber) == 0 {
					return ErrRevoked
				}
			}
		}
		if complete {
			return nil
		}
	}
	return ErrMissingCRL
}

func (a *Authority) issuerList(issuer *x509.Certificate, now time.Time) *x509.RevocationList {
	var current *x509.RevocationList
	for _, list := range a.lists {
		if !bytes.Equal(list.RawIssuer, issuer.RawSubject) || now.Before(list.ThisUpdate) ||
			!now.Before(list.NextUpdate) || list.CheckSignatureFrom(issuer) != nil {
			continue
		}
		if current == nil || list.ThisUpdate.After(current.ThisUpdate) ||
			(list.ThisUpdate.Equal(current.ThisUpdate) && list.Number != nil && current.Number != nil && list.Number.Cmp(current.Number) > 0) {
			current = list
		}
	}
	return current
}
