//go:build linux && interop

package integration

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The Go and OpenSSL processes receive different short-lived station
// credentials under one private CA. No test keys are stored in the tree.
func pairCredentials(t *testing.T, servers ...interopServer) {
	t.Helper()
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	write := func(dir, name, kind string, data []byte) {
		t.Helper()
		block := pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data})
		if err := os.WriteFile(filepath.Join(dir, name), block, 0600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	rootKey := key()
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "APRS isolated test authority"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	ca, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(ca)
	if err != nil {
		t.Fatal(err)
	}
	for i, station := range servers {
		k := key()
		keyDER, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{
			SerialNumber: big.NewInt(int64(i + 2)),
			Subject: pkix.Name{CommonName: "Lab station", ExtraNames: []pkix.AttributeTypeAndValue{{
				Type: []int{1, 3, 6, 1, 4, 1, 12348, 1, 1}, Value: station.id,
			}}},
			NotBefore: root.NotBefore, NotAfter: root.NotAfter,
			BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, leaf, root, &k.PublicKey, rootKey)
		if err != nil {
			t.Fatal(err)
		}
		write(station.dir, "ca.pem", "CERTIFICATE", ca)
		write(station.dir, "cert.pem", "CERTIFICATE", der)
		write(station.dir, "key.pem", "PRIVATE KEY", keyDER)
	}
}
