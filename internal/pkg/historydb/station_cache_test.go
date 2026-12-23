package historydb

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestStationCacheRefreshExpiryAndEviction(t *testing.T) {
	c := newStationCache[int](2, time.Hour)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.set("A", 1)
	now = now.Add(time.Minute)
	c.set("B", 2)
	now = now.Add(time.Minute)
	c.set("a", 3)
	c.set("C", 4)
	if _, ok := c.get("B"); ok {
		t.Fatal("oldest updated entry was retained")
	}
	if v, ok := c.get("A"); !ok || v != 3 {
		t.Fatal("refresh lost its value or eviction protection")
	}
	if s := c.stats(); s.Entries != 2 || s.Evicted != 1 {
		t.Fatal(s)
	}
	now = now.Add(time.Hour)
	if _, ok := c.get("A"); ok {
		t.Fatal("lookup extended retention")
	}
	c.set("D", 5)
	if s := c.stats(); s.Entries != 1 || s.Evicted != 1 || s.Expired != 2 {
		t.Fatal(s)
	}
	if !c.take("d") || c.take("D") {
		t.Fatal("take did not consume exactly once")
	}
}

func TestStationCacheConcurrentCapacity(t *testing.T) {
	c := newStationCache[int](32, time.Hour)
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 1000 {
				key := fmt.Sprintf("%d-%d", worker, i)
				c.set(key, i)
				c.get(key)
				if i%3 == 0 {
					c.take(key)
				}
				if c.stats().Entries > 32 {
					t.Error("cache exceeded capacity")
				}
			}
		})
	}
	wg.Wait()
}

func TestHeardExpiryDoesNotNeedSweep(t *testing.T) {
	h := NewHeardListTTL(time.Hour)
	now := time.Now()
	h.cache.now = func() time.Time { return now }
	h.Add("CALL")
	now = now.Add(time.Hour)
	if h.Heard("CALL") || h.Take("CALL") {
		t.Fatal("expired heard entry matched")
	}
	if s := h.Stats(); s.Entries != 0 || s.Expired != 1 {
		t.Fatal(s)
	}
}
