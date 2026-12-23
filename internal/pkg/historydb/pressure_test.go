package historydb

import (
	"strconv"
	"testing"
	"time"
)

func TestPositionPressureHysteresisAcrossRestart(t *testing.T) {
	now := time.Now()
	create := func() *PositionHistory {
		h := NewPositionHistory()
		h.SetRetention(24 * time.Hour)
		h.cache.capacity = 20
		h.cache.now = func() time.Time { return now }
		return h
	}
	h := create()
	// Discard the first record at the high-water mark. Seventeen entries
	// remain, between the thresholds, until the second record expires
	h.Update("OLD", 0, 0)
	now = now.Add(2 * time.Hour)
	h.Update("EARLY", 0, 0)
	now = now.Add(time.Minute)
	for i := range 15 {
		h.Update(strconv.Itoa(i), 1, 2)
	}
	if s := h.Stats(); s.Entries != 17 || s.Retention != 24*time.Hour || s.Expired != 0 {
		t.Fatal(s)
	}
	h.Update("LAST", 3, 4)
	if s := h.Stats(); s.Entries != 17 || s.Retention != time.Hour || s.Expired != 1 || s.Evicted != 0 {
		t.Fatal(s)
	}
	saved, pressure := h.Snapshot()
	if !pressure || len(saved) != 17 || saved[0].Call != "EARLY" {
		t.Fatal("incorrect pressure snapshot")
	}
	h = create()
	h.Restore(saved, pressure)
	h.SetRetention(36 * time.Hour)
	if h.Retention() != time.Hour {
		t.Fatal("restart or reload lost the short lifetime")
	}
	now = now.Add(59 * time.Minute)
	if _, _, ok := h.Get("EARLY"); ok {
		t.Fatal("expired entry returned before cleanup")
	}
	h.Cleanup()
	if s := h.Stats(); s.Entries != 16 || s.Retention != 36*time.Hour || s.Expired != 1 {
		t.Fatal(s)
	}
	if _, _, ok := h.Get("EARLY"); ok {
		t.Fatal("recovery revived a stale position")
	}
	if _, _, ok := h.Get("LAST"); !ok {
		t.Fatal("recovery dropped a recent position")
	}
}

func TestPositionPressureHonoursShorterLimit(t *testing.T) {
	now := time.Now()
	h := NewPositionHistory()
	h.cache.capacity = 10
	h.cache.now = func() time.Time { return now }
	h.SetRetention(10 * time.Minute)
	for i := range 11 {
		h.Update(strconv.Itoa(i), 1, 2)
	}
	if s := h.Stats(); s.Entries != 10 || s.Evicted != 1 || s.Retention != 10*time.Minute {
		t.Fatal(s)
	}
	now = now.Add(10 * time.Minute)
	h.SetRetention(0)
	if s := h.Stats(); s.Entries != 0 || s.Expired != 10 || s.Retention != posTTL {
		t.Fatal(s)
	}
}

func TestPositionRestoreAlreadyUnderPressure(t *testing.T) {
	now := time.Now()
	h := NewPositionHistory()
	h.cache.capacity = 10
	h.cache.now = func() time.Time { return now }
	var old []Station
	for i := range 9 {
		old = append(old, Station{Call: strconv.Itoa(i), Updated: now.Add(-2 * time.Hour)})
	}
	// An older version may transfer a full cache with no pressure flag
	h.Restore(old, false)
	if s := h.Stats(); s.Entries != 0 || s.Expired != 9 || s.Retention != posTTL {
		t.Fatal(s)
	}
}
