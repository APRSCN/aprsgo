package trust

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCallsignIdentity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values []any
		login  string
		accept bool
	}{
		{"station", []any{"N0CALL"}, "n0call-2", true},
		{"SSID", []any{"n0call-3"}, "N0CALL-9", true},
		{"missing", nil, "N0CALL", false},
		{"wrong type", []any{42}, "N0CALL", false},
		{"empty", []any{"", "N0CALL"}, "N0CALL", false},
		{"repeated", []any{"N0CALL", "N0CALL"}, "N0CALL", false},
		{"multiple", []any{"N0CALL", "AB1CD"}, "N0CALL", false},
		{"malformed", []any{"N0CALL--"}, "N0CALL", false},
		{"malformed login", []any{"N0CALL"}, "N0CALL-", false},
		{"non ASCII", []any{"K1AA"}, "K1AA", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &x509.Certificate{Subject: pkix.Name{CommonName: "N0CALL"}}
			for _, v := range tc.values {
				c.Subject.Names = append(c.Subject.Names, pkix.AttributeTypeAndValue{Type: callOID, Value: v})
			}
			if got := Matches(c, tc.login); got != tc.accept {
				t.Errorf("Matches = %v, want %v", got, tc.accept)
			}
		})
	}
}

type issuer struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func issue(t *testing.T, parent *issuer, serial int64, name string, ca bool) issuer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, IsCA: ca, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	if ca {
		c.KeyUsage |= x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	} else {
		c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		c.Subject.ExtraNames = []pkix.AttributeTypeAndValue{{Type: callOID, Value: "N0CALL"}}
	}
	if parent == nil {
		parent = &issuer{c, key}
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent.cert, &key.PublicKey, parent.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return issuer{cert, key}
}

func (i issuer) list(t *testing.T, n int64, at time.Time, revoked int64, exts ...pkix.Extension) []byte {
	t.Helper()
	crl := &x509.RevocationList{
		Number: big.NewInt(n), ThisUpdate: at, NextUpdate: at.Add(time.Hour), ExtraExtensions: exts,
	}
	if revoked > 0 {
		crl.RevokedCertificateEntries = []x509.RevocationListEntry{{SerialNumber: big.NewInt(revoked), RevocationTime: at}}
	}
	der, err := x509.CreateRevocationList(rand.Reader, crl, i.cert, i.key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der})
}

func TestChainAndRevocation(t *testing.T) {
	root := issue(t, nil, 1, "Root", true)
	middle := issue(t, &root, 2, "Radio", true)
	leaf := issue(t, &middle, 3, "Station", false)
	other := issue(t, &root, 4, "Radio", true)
	path := t.TempDir()
	ca, crl := filepath.Join(path, "root.pem"), filepath.Join(path, "list.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.cert.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	chain := []*x509.Certificate{leaf.cert, middle.cert}
	a, err := Load(ca, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Verify(chain, x509.ExtKeyUsageClientAuth); err != nil || !Matches(leaf.cert, "N0CALL-8") {
		t.Fatalf("client identity validation: %v", err)
	}
	if err := a.Verify(chain, x509.ExtKeyUsageServerAuth); err == nil {
		t.Fatal("accepted wrong extended key usage")
	}
	if err := a.Verify(chain[:1], x509.ExtKeyUsageClientAuth); err == nil {
		t.Fatal("accepted an incomplete chain")
	}
	if err := a.Verify(nil, x509.ExtKeyUsageClientAuth); !errors.Is(err, ErrNoCertificate) {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	validRoot := root.list(t, 1, at, 0)
	valid := middle.list(t, 1, at, 0)
	revoked := middle.list(t, 2, at, 3)
	for _, tc := range []struct {
		name    string
		bundles [][]byte
		want    error
	}{
		{"valid", [][]byte{validRoot, valid}, nil},
		{"missing parent", [][]byte{valid}, ErrMissingCRL},
		{"revoked intermediate", [][]byte{root.list(t, 1, at, 2), valid}, ErrRevoked},
		{"revoked client", [][]byte{validRoot, revoked}, ErrRevoked},
		{"newest first", [][]byte{validRoot, revoked, valid}, ErrRevoked},
		{"newest last", [][]byte{validRoot, valid, revoked}, ErrRevoked},
		{"wrong signer", [][]byte{validRoot, other.list(t, 1, at, 0)}, ErrMissingCRL},
		{"stale", [][]byte{validRoot, middle.list(t, 1, at.Add(-2*time.Hour), 0)}, ErrMissingCRL},
		{"premature", [][]byte{validRoot, middle.list(t, 1, at.Add(time.Hour), 0)}, ErrMissingCRL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var data []byte
			for _, b := range tc.bundles {
				data = append(data, b...)
			}
			if err := os.WriteFile(crl, data, 0600); err != nil {
				t.Fatal(err)
			}
			a, err := Load(ca, crl)
			if err != nil {
				t.Fatal(err)
			}
			if got := a.Verify(chain, x509.ExtKeyUsageClientAuth); !errors.Is(got, tc.want) {
				t.Errorf("Verify = %v, want %v", got, tc.want)
			}
		})
	}
	for _, ext := range []pkix.Extension{
		{Id: asn1.ObjectIdentifier{2, 5, 29, 27}, Value: []byte{2, 1, 1}},
		{Id: asn1.ObjectIdentifier{2, 5, 29, 28}, Value: []byte{48, 0}},
		{Id: asn1.ObjectIdentifier{1, 2, 3, 4}, Critical: true, Value: []byte{5, 0}},
	} {
		if err := os.WriteFile(crl, middle.list(t, 1, at, 0, ext), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(ca, crl); err == nil {
			t.Errorf("accepted unsupported extension %s", ext.Id)
		}
	}
}
