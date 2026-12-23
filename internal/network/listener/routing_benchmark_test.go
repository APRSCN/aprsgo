package listener

import (
	"testing"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/filter"
	"github.com/APRSCN/aprsutils/parser"
)

// BenchmarkDeliveryFilter isolates the per-subscriber decision for a shared
// publication. No network writes or test client scheduling are measured.
func BenchmarkDeliveryFilter(b *testing.B) {
	p, err := parser.Parse("SRC01>APRS,qAR,IGATE:>status")
	if err != nil {
		b.Fatal(err)
	}
	for _, expr := range []string{"b/SRC00", "b/SRC01", "b/SRC*", "p/SRC", "t/s", "m/50"} {
		b.Run(expr, func(b *testing.B) {
			c := clientSession{heard: historydb.NewHeardList(), courtesy: historydb.NewHeardList(),
				listenerConfig: &listenerPort{compiledFilter: filter.Compile("")}}
			snap := deliverState{loggedIn: true, connected: true, callSign: "N5CAL", compiledFilter: filter.Compile(expr)}
			b.ReportAllocs()
			for b.Loop() {
				c.shouldDeliver(&snap, &p)
			}
		})
	}
}

// BenchmarkClientDelivery measures the allocations per selected, text-mode
// recipient of one shared publication, without opening a socket
func BenchmarkClientDelivery(b *testing.B) {
	p, err := parser.Parse("SRC01>APRS,qAR,IGATE:!4903.50N/07201.75W>mobile")
	if err != nil {
		b.Fatal(err)
	}
	bus := dataplane.NewBus(1)
	items, stop := bus.Subscribe()
	defer stop()
	if _, err := bus.Publish(p, dataplane.Origin{Kind: dataplane.Upstream}); err != nil {
		b.Fatal(err)
	}
	item := <-items
	c := clientSession{sendCh: make(chan *outputLine, 1), heard: historydb.NewHeardList(), courtesy: historydb.NewHeardList()}
	snap := deliverState{compiledFilter: filter.Compile("p/SRC")}
	b.ReportAllocs()
	for b.Loop() {
		if err := c.deliverPacket(&snap, item); err != nil {
			b.Fatal(err)
		}
		line := <-c.sendCh
		c.outQBytes.Add(-int64(len(line.wire)))
	}
}
