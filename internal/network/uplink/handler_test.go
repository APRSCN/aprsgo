package uplink

import (
	"testing"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
)

func TestUpstreamCannotBypassAdmission(t *testing.T) {
	var cfg config.StaticConfig
	cfg.Server.ID = "TESTING"
	cfg.Server.DisallowUnverified = true
	config.Set(cfg)
	dataplane.Default = dataplane.NewBus(10)
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	for _, raw := range []string{"SRC>APRS,qAR,TESTING:>loop", "SRC>APRS,NOGATE:>blocked", "SRC>APRS:?APRS?"} {
		recvHandler(raw, "UPSTREAM", "127.0.0.1")
		select {
		case item := <-ch:
			t.Fatalf("upstream bypassed admission: %+v", item)
		default:
		}
	}
	raw := "SRC>APRS,qAR,IGATE:>valid"
	recvHandler(raw, "UPSTREAM", "127.0.0.1")
	recvHandler(raw, "UPSTREAM2", "127.0.0.2")
	for i := range 2 {
		select {
		case item := <-ch:
			if item.Origin.Kind != dataplane.Upstream || item.Dupe != (i == 1) || item.Data.Raw != raw {
				t.Fatalf("wrong upstream item: %+v", item)
			}
		default:
			t.Fatal("upstream item missing")
		}
	}
}
