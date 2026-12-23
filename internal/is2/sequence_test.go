package is2

import (
	"math"
	"testing"
	"time"
)

func TestSequenceReorderingWrapAndExpiry(t *testing.T) {
	now := time.Unix(1730000000, 0)
	var s Sequence
	for _, n := range []uint32{math.MaxUint32 - 1, 0, math.MaxUint32, 0, 3, 2} {
		s.Receive(n, now)
	}
	if f := s.Stats(now.Add(9 * time.Second)); f.Received != 6 || f.Duplicates != 1 || f.Lost != 0 || f.Late != 0 {
		t.Fatalf("unexpected wrap or reorder: %+v", f)
	}
	s.Receive(1, now.Add(11*time.Second))
	s.Rejected()
	s.Sent()
	f := s.Stats(now.Add(12 * time.Second))
	if f.Late != 1 || f.Lost != 1 || f.RecentLost != 1 || f.RecentReceived != 7 || f.Rejected != 1 || f.Sent != 1 {
		t.Fatalf("unexpected expiry: %+v", f)
	}
	f = s.Stats(now.Add(312 * time.Second))
	if f.Lost != 1 || f.RecentLost != 0 || f.RecentReceived != 0 || f.Period != 300 {
		t.Fatalf("unexpected rolling period: %+v", f)
	}
}

func TestSequenceRestartAndLongLoss(t *testing.T) {
	now := time.Unix(1730000000, 0)
	var s Sequence
	s.Receive(8000, now)
	for n := range uint32(4) {
		s.Receive(n, now)
	}
	f := s.Stats(now)
	if f.Lost+f.Late+f.Duplicates != 0 {
		t.Fatalf("restart counted as loss: %+v", f)
	}
	s.Receive(104, now)
	if f = s.Stats(now); f.Lost != 37 {
		t.Fatalf("unsettled gap: %+v", f)
	}
	if f = s.Stats(now.Add(15 * time.Second)); f.Lost != 100 {
		t.Fatalf("settled gap: %+v", f)
	}
}
