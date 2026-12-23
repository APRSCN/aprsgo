package dataplane

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"testing/synctest"
)

func TestOverflowDisconnectIsolatedAndObservable(t *testing.T) {
	b := NewBus(1)
	a := b.SubscribeWithOptions(SubscriptionOptions{Policy: Disconnect})
	other := b.SubscribeWithOptions(SubscriptionOptions{Policy: Disconnect})
	fast := b.SubscribeWithOptions(SubscriptionOptions{Policy: Disconnect})
	defer fast.Stop()
	b.broadcast(Item{})
	<-fast.Items()
	b.broadcast(Item{})
	for _, slow := range []*Subscription{a, other} {
		select {
		case <-slow.Done():
		default:
			t.Fatal("slow subscriber did not stop")
		}
		if !errors.Is(slow.Err(), ErrOverflow) {
			t.Fatal(slow.Err())
		}
		if got := slow.Stats(); got.Dropped != 1 || got.Abandoned != 1 || got.Pending != 0 {
			t.Fatal(got)
		}
		slow.Stop()
	}
	<-fast.Items()
	if got := b.Stats(); got.Subscribers != 1 || got.Overflows != 2 || got.Dropped != 2 || got.Abandoned != 2 {
		t.Fatal(got)
	}
	b.broadcast(Item{})
	<-fast.Items()
}

func TestDropNewestAndRelayEligibility(t *testing.T) {
	b := NewBus(1)
	s := b.SubscribeWithOptions(SubscriptionOptions{Policy: DropNewest, Feed: RelayPackets})
	defer s.Stop()
	for range 20 {
		b.broadcast(Item{Origin: Origin{Kind: Upstream}})
	}
	for range 3 {
		b.broadcast(Item{Origin: Origin{Kind: Downstream}})
	}
	if got := s.Stats(); got.Dropped != 2 || got.Pending != 1 || got.Stopped {
		t.Fatal(got)
	}
	<-s.Items()
	b.broadcast(Item{Origin: Origin{Kind: Downstream}})
	<-s.Items()
}

func TestFeedSelectionPrecedesQueueAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		feed PacketFeed
		dupe bool
	}{
		{"normal", UniquePackets, false},
		{"dupefeed", DuplicatePackets, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := NewBus(1)
			s := b.SubscribeWithOptions(SubscriptionOptions{Feed: tc.feed})
			defer s.Stop()
			observer, stop := b.Subscribe()
			defer stop()
			b.broadcast(Item{Dupe: tc.dupe})
			if got := <-observer; got.Dupe != tc.dupe {
				t.Fatal("observer did not receive the selected packet")
			}
			// Keep the selected packet queued during a burst from the other feed
			for range 1000 {
				b.broadcast(Item{Dupe: !tc.dupe})
				if got := <-observer; got.Dupe == tc.dupe {
					t.Fatal("observer did not receive the other feed")
				}
			}
			if got := s.Stats(); got.Stopped || got.Pending != 1 || got.Dropped != 0 || got.Abandoned != 0 {
				t.Fatalf("other feed consumed queue capacity: %+v", got)
			}
			if got := <-s.Items(); got.Dupe != tc.dupe {
				t.Fatal("wrong packet retained")
			}
			if err := s.Barrier(t.Context(), func() {}); err != nil {
				t.Fatal(err)
			}
			if (<-s.Items()).Barrier == nil || b.Stats().Overflows != 0 {
				t.Fatal("missing upgrade barrier or unexpected overflow")
			}
		})
	}
}

func TestFullBarrierDoesNotBlockStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBus(1)
		s := b.SubscribeWithOptions(SubscriptionOptions{})
		b.broadcast(Item{})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		complete := make(chan error, 1)
		go func() {
			complete <- s.Barrier(ctx, func() {})
		}()
		synctest.Wait()
		if !b.mu.TryLock() {
			cancel()
			<-complete
			t.Fatal("blocked upgrade marker holds the bus lock")
		}
		b.mu.Unlock()
		s.Stop()
		if err := <-complete; !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
		if got := b.Stats(); got.Abandoned != 1 || got.Subscribers != 0 {
			t.Fatal(got)
		}
	})
}

func TestCancelledBarrierPreservesSubscription(t *testing.T) {
	b := NewBus(1)
	s := b.SubscribeWithOptions(SubscriptionOptions{})
	defer s.Stop()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Barrier(ctx, func() {}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	b.broadcast(Item{})
	if got := <-s.Items(); got == nil || got.Barrier != nil {
		t.Fatal("cancelled marker displaced the next packet")
	}
}

func TestAbandonedBarrierIsNotLostTraffic(t *testing.T) {
	b := NewBus(1)
	s := b.SubscribeWithOptions(SubscriptionOptions{})
	if err := s.Barrier(t.Context(), func() {}); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if s.Stats().Abandoned != 0 || b.Stats().Abandoned != 0 {
		t.Fatal("drain marker counted as a dropped packet")
	}
	if err := s.Barrier(t.Context(), func() {}); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}

func TestConcurrentPublishStop(t *testing.T) {
	b := NewBus(4)
	var wg sync.WaitGroup
	for range 50 {
		s := b.SubscribeWithOptions(SubscriptionOptions{Policy: Disconnect})
		wg.Go(func() {
			for range 20 {
				b.broadcast(Item{})
			}
		})
		wg.Go(func() { s.Stop(); s.Stop(); _ = s.Stats() })
	}
	wg.Wait()
	if b.Stats().Subscribers != 0 {
		t.Fatal(b.Stats())
	}
}

func TestSelfUploadsCannotOverflowOwnSubscription(t *testing.T) {
	b := NewBus(1)
	origin := ClientOrigin("TX")
	s := b.SubscribeWithOptions(SubscriptionOptions{ExcludeSession: origin.Session})
	defer s.Stop()
	for range 1000 {
		b.broadcast(Item{Origin: origin})
	}
	if got := s.Stats(); got.Pending != 0 || got.Dropped != 0 || got.Stopped {
		t.Fatal(got)
	}
	for _, from := range []Origin{ClientOrigin("OTHER"), {Kind: Downstream}, {Kind: Peer}} {
		b.broadcast(Item{Origin: from})
		if got := <-s.Items(); got.Origin != from {
			t.Fatal(got)
		}
	}
}

func TestStopReleasesQueueStorage(t *testing.T) {
	b := NewBus(2)
	subs := make([]*Subscription, 8)
	for i := range subs {
		subs[i] = b.SubscribeWithOptions(SubscriptionOptions{})
	}
	for _, index := range []int{7, 1, 3, 0, 5, 6, 4, 2} {
		subs[index].Stop()
		subs[index].Stop()
		if subs[index].Stats().Pending != 0 {
			t.Fatal("stopped queue retained items")
		}
		for _, slot := range b.subscribers[len(b.subscribers):cap(b.subscribers)] {
			if slot != nil {
				t.Fatal("subscriber backing storage still references a queue")
			}
		}
		b.broadcast(Item{})
		for _, s := range subs {
			st := s.Stats()
			if st.Stopped {
				continue
			}
			if st.Pending != 1 {
				t.Fatalf("live subscriber got %d copies", st.Pending)
			}
			<-s.Items()
		}
	}
}
