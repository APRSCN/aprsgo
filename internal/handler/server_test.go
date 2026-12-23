package handler

import (
	"net"
	"net/http"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"
)

func TestHTTPBindFailureReturnsError(t *testing.T) {
	logger.L = zap.NewNop()
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	var cfg config.StaticConfig
	cfg.Server.Status.Host = "127.0.0.1"
	cfg.Server.Status.Port = blocker.Addr().(*net.TCPAddr).Port
	config.Set(cfg)
	if server, err := Run(fstest.MapFS{}); err == nil || server != nil {
		t.Fatal("HTTP bind failure not returned")
	}
}

func TestHTTPReadyAndConcurrentShutdownReleaseSocket(t *testing.T) {
	logger.L = zap.NewNop()
	var cfg config.StaticConfig
	cfg.Server.Status.Host = "127.0.0.1"
	config.Set(cfg)
	s, err := Run(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ready")}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(time.Second)
	addr := s.ports[binding{cfg.Server.Status, combinedPort}].Addr().String()
	client := &http.Client{Timeout: time.Second}
	response, err := client.Get("http://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	client.CloseIdleConnections()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.Shutdown(time.Second); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	select {
	case <-s.Done():
	default:
		t.Fatal("shutdown returned with serving worker alive")
	}
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = rebound.Close()
}
