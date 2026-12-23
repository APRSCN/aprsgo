package listener

import (
	"fmt"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"
)

func TestListenerModeSelectsQPolicy(t *testing.T) {
	logger.L = zap.NewNop()
	for _, mode := range []string{"client", "igate", "userfilter", "clientonly"} {
		t.Run(mode, func(t *testing.T) {
			cfg := testConfig()
			lc := config.ListenerConfig{Mode: mode, Protocol: "tcp", Host: "127.0.0.1"}
			cfg.Server.Listeners = []config.ListenerConfig{lc}
			if err := config.Validate(cfg); err != nil {
				t.Fatal(err)
			}
			config.Set(cfg)
			dataplane.Default = dataplane.NewBus(10)
			ch, unsub := dataplane.Default.Subscribe()
			defer unsub()
			l, err := buildListener(lc, 128)
			if err != nil {
				t.Fatal(err)
			}
			if err := l.tcpServer.Start("127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
			defer l.stop()
			conn, _ := loginReloadClient(t, l.tcpServer.listener.Addr().String(), "TEST1")
			defer conn.Close()
			qWith, qWithout := "qAR", "qAS"
			if mode == "clientonly" {
				qWith, qWithout = "qAo", "qAO"
			}
			for _, tc := range []struct{ input, want string }{
				{"SRC>DST,qAR,TEST1:>with Q", "SRC>DST," + qWith + ",TEST1:>with Q"},
				{"SRC>DST:>without Q", "SRC>DST," + qWithout + ",TEST1:>without Q"},
				{"TEST1>DST:>own", "TEST1>DST,TCPIP*,qAC,TESTING:>own"},
			} {
				if _, err := fmt.Fprintf(conn, "%s\r\n", tc.input); err != nil {
					t.Fatal(err)
				}
				select {
				case item := <-ch:
					if item.Data.Raw != tc.want {
						t.Errorf("got %q, want %q", item.Data.Raw, tc.want)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("missing packet")
				}
			}
		})
	}
}
