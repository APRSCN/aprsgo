package historydb

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

func BenchmarkStationCacheChurn(b *testing.B) {
	c := newStationCache[coordinates](maxPositions, posTTL)
	for i := range maxPositions {
		c.set(fmt.Sprintf("S%08d", i), coordinates{1, 2})
	}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		c.set(fmt.Sprintf("N%08d", i), coordinates{1, 2})
	}
}

func BenchmarkDedupAdmission(b *testing.B) {
	for _, special := range []bool{false, true} {
		b.Run(fmt.Sprintf("special=%v", special), func(b *testing.B) {
			d := NewDupeChecker(30 * time.Second)
			clock := time.Now()
			d.now = func() time.Time { return clock }
			payload := strings.Repeat("x", 460)
			if special {
				payload += "\x81\x01\x7f "
			}
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				clock = clock.Add(10 * time.Millisecond)
				if _, err := d.Seen(fmt.Sprintf("SRC>APRS:>%08d%s", i, payload)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Run with -benchtime=1x. Live heap deltas include maps, lists and stored keys;
// they exclude sockets, goroutine stacks and allocator/RSS retention.
func BenchmarkCacheFootprint(b *testing.B) {
	for _, kind := range []string{"positions", "heard", "dedup-ascii", "dedup-variants"} {
		b.Run(kind, func(b *testing.B) {
			for range b.N {
				runtime.GC()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				var cache any
				entries := 0
				switch kind {
				case "positions":
					c := NewPositionHistory()
					for i := range maxPositions {
						c.Update(fmt.Sprintf("S%08d", i), 1, 2)
					}
					cache, entries = c, c.Len()
				case "heard":
					c := NewHeardList()
					for i := range maxHeard {
						c.Add(fmt.Sprintf("S%08d", i))
					}
					cache, entries = c, c.Len()
				default:
					c := NewDupeChecker(30 * time.Second)
					clock := time.Now()
					c.now = func() time.Time { return clock }
					payload := strings.Repeat("x", 460)
					if kind == "dedup-variants" {
						payload += "\x81\x01\x7f "
					}
					for i := 0; ; i++ {
						_, err := c.Seen(fmt.Sprintf("SRC>APRS:>%08d%s", i, payload))
						if err == ErrDupeCapacity {
							break
						}
						if err != nil {
							b.Fatal(err)
						}
					}
					cache, entries = c, c.Stats().Entries
				}
				runtime.GC()
				runtime.ReadMemStats(&after)
				live := int64(after.HeapAlloc) - int64(before.HeapAlloc)
				b.ReportMetric(float64(live), "live-B")
				b.ReportMetric(float64(live)/float64(entries), "B/entry")
				b.ReportMetric(float64(entries), "entries")
				runtime.KeepAlive(cache)
			}
		})
	}
}

func BenchmarkEmptyCourtesyLookup(b *testing.B) {
	h := NewHeardList()
	b.ReportAllocs()
	for b.Loop() {
		if h.Heard("SRC010001") {
			b.Fatal("empty list matched a station")
		}
	}
}
