package listener

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reloadCertificate(t *testing.T, dir string, serial int64) (certFile, keyFile string, roots *x509.CertPool) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(serial), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	roots = x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("certificate not loaded")
	}
	return
}

func TestReloadTLSUsesNewConfigWithoutDroppingExistingSession(t *testing.T) {
	cfg := initReloadTest(t)
	srv := snapshotListeners()[0].tcpServer
	addr := srv.listener.Addr().String()
	plain, reader := loginReloadClient(t, addr, "PLAIN")
	dir := t.TempDir()
	for serial := int64(1); serial <= 2; serial++ {
		cert, key, roots := reloadCertificate(t, dir, serial)
		cfg.Server.Listeners[0].TLS = true
		cfg.Server.Listeners[0].Cert, cfg.Server.Listeners[0].Key = cert, key
		applyListeners(t, cfg)
		if snapshotListeners()[0].tcpServer != srv {
			t.Fatal("TLS update replaced listener")
		}
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
		if err != nil {
			t.Fatal(err)
		}
		if got := conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64(); got != serial {
			t.Fatalf("certificate serial = %d", got)
		}
		if got := readLine(t, bufio.NewReader(conn), conn); !strings.HasPrefix(got, "# ") {
			t.Fatalf("TLS greeting = %q", got)
		}
		_ = conn.Close()
		pingReloadClient(t, plain, reader)
	}
}
