package dataplane

import (
	"fmt"
	"testing"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsutils/parser"
	"github.com/APRSCN/aprsutils/qConstruct"
)

func BenchmarkSubscriptionLifecycle(b *testing.B) {
	bus := NewBus(100)
	b.ReportAllocs()
	for b.Loop() {
		s := bus.SubscribeWithOptions(SubscriptionOptions{Policy: Disconnect})
		s.Stop()
	}
}

func BenchmarkPacketAdmission(b *testing.B) {
	for _, listeners := range []int{1, 8, 32} {
		b.Run(fmt.Sprint(listeners), func(b *testing.B) {
			cfg := config.StaticConfig{}
			cfg.Server.ID = "TESTING"
			cfg.Server.DisallowUnverified = true
			cfg.Server.Listeners = make([]config.ListenerConfig, listeners)
			for i := range cfg.Server.Listeners {
				cfg.Server.Listeners[i].ACL = []string{"allow 127.0.0.1/32", "deny 0.0.0.0/0"}
			}
			config.Set(cfg)
			qcfg := qConstruct.QConfig{ClientLogin: "IGATE", IsVerified: true, ConnectionType: qConstruct.ConnectionVerified}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Prepare("SRC>APRS,WIDE1-1:!6013.69N/02450.97E&", qcfg); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Drain each round to measure fan-out cost separately from socket scheduling.
func BenchmarkBroadcast(b *testing.B) {
	for _, clients := range []int{100, 1000} {
		b.Run(fmt.Sprint(clients), func(b *testing.B) {
			bus := NewBus(100)
			subs := make([]*Subscription, clients)
			for i := range subs {
				subs[i] = bus.SubscribeWithOptions(SubscriptionOptions{Policy: Disconnect})
			}
			defer func() {
				for _, s := range subs {
					s.Stop()
				}
			}()
			item := Item{Data: parser.Parsed{Raw: "SRC>APRS,qAR,GATE:>broadcast"}, Origin: Origin{Kind: Upstream}}
			b.ReportAllocs()
			for b.Loop() {
				bus.broadcast(item)
				for _, sub := range subs {
					if _, ok := <-sub.Items(); !ok {
						b.Fatal("unexpected overflow")
					}
				}
			}
		})
	}
}

// Keep the connected population constant while replacing one session per
// operation, so disconnection cost is visible on a busy server
func BenchmarkSubscriberTurnover(b *testing.B) {
	for _, size := range []int{1000, 4096, 10000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			bus := NewBus(1)
			active := make([]*Subscription, size)
			for i := range active {
				active[i] = bus.SubscribeWithOptions(SubscriptionOptions{})
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				i = (i + 137) % len(active)
				active[i].Stop()
				active[i] = bus.SubscribeWithOptions(SubscriptionOptions{})
			}
		})
	}
}
