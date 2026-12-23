package dataplane

import (
	"context"
	"errors"
	"net"
	"sync"
)

// ErrOverflow indicates that a slow subscriber exhausted its queue.
var ErrOverflow = errors.New("packet subscription overflow")

// OverflowPolicy determines how a full subscription queue handles new data.
type OverflowPolicy uint8

const (
	// Disconnect closes the subscription and abandons its queued packets.
	Disconnect OverflowPolicy = iota
	// DropNewest discards only the incoming packet and records the loss.
	DropNewest
)

// PacketFeed selects which publications can use a subscription's queue.
type PacketFeed uint8

const (
	// AllPackets includes both unique packets and their duplicates.
	AllPackets PacketFeed = iota
	// UniquePackets carries the normal client feed.
	UniquePackets
	// DuplicatePackets carries the diagnostic dupefeed.
	DuplicatePackets
	// RelayPackets includes only unique local input eligible for server links.
	RelayPackets
)

// SubscriptionOptions controls routing and overflow handling for a single
// consumer.
type SubscriptionOptions struct {
	Name   string
	Policy OverflowPolicy
	Feed   PacketFeed
	// ExcludeSession avoids queuing a downstream session's own uploads.
	// Zero disables this exclusion; submit origins have no session identity.
	ExcludeSession uint64
}

// Subscription is owned by the bus. Consumers release it with Stop; Done is
// closed immediately on overflow under Disconnect, even with a blocked reader.
type Subscription struct {
	bus       *Bus
	index     int // slot in bus.subscribers, protected by bus.mu
	options   SubscriptionOptions
	items     chan *Item
	done      chan struct{}
	barriers  sync.WaitGroup
	stopped   bool
	err       error
	dropped   uint64
	abandoned uint64
}

// QueueStats captures the occupancy and cumulative losses of one queue.
type QueueStats struct {
	Name      string `json:"name"`
	Policy    string `json:"policy"`
	Pending   int    `json:"pending"`
	Capacity  int    `json:"capacity"`
	Dropped   uint64 `json:"dropped"`
	Abandoned uint64 `json:"abandoned"`
	Stopped   bool   `json:"stopped"`
}

// BusStats contains aggregate publication, subscription and loss counters.
type BusStats struct {
	Uniques     uint64 `json:"uniques"`
	Duplicates  uint64 `json:"duplicates"`
	Subscribers int    `json:"subscribers"`
	Dropped     uint64 `json:"dropped"`
	Abandoned   uint64 `json:"abandoned"`
	Overflows   uint64 `json:"overflows"`
}

// Stats returns a copy of the current counters and queue state.
func (b *Bus) Stats() BusStats {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return BusStats{Uniques: b.uniques.Load(), Subscribers: len(b.subscribers), Dropped: b.dropped.Load(), Abandoned: b.abandoned.Load(), Overflows: b.overflows.Load(), Duplicates: b.duplicates.Load()}
}

// Items shares immutable publications; consumers must not mutate their fields.
func (s *Subscription) Items() <-chan *Item { return s.items }

// Done is closed when delivery stops, including after an overflow.
func (s *Subscription) Done() <-chan struct{} { return s.done }

// Err returns the terminal subscription error, or nil for a normal stop.
func (s *Subscription) Err() error {
	s.bus.mu.RLock()
	defer s.bus.mu.RUnlock()
	return s.err
}

// Stats returns a copy of the current counters and queue state.
func (s *Subscription) Stats() QueueStats {
	s.bus.mu.RLock()
	defer s.bus.mu.RUnlock()
	policy := "disconnect"
	if s.options.Policy == DropNewest {
		policy = "drop_newest"
	}
	return QueueStats{s.options.Name, policy, len(s.items), cap(s.items), s.dropped, s.abandoned, s.stopped}
}

// SubscribeWithOptions attaches an independent queue. The caller must stop the
// subscription when the consumer exits.
func (b *Bus) SubscribeWithOptions(options SubscriptionOptions) *Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := &Subscription{
		bus: b, index: len(b.subscribers), options: options,
		items: make(chan *Item, b.bufferSize), done: make(chan struct{}),
	}
	b.subscribers = append(b.subscribers, s)
	return s
}

// Subscribe is a best-effort observation queue. Network consumers choose an
// explicit policy with SubscribeWithOptions and expose its counters.
func (b *Bus) Subscribe() (<-chan *Item, func()) {
	s := b.SubscribeWithOptions(SubscriptionOptions{Policy: DropNewest})
	return s.Items(), s.Stop
}

// Stop detaches the subscriber, abandoning buffered items. Repeated calls are
// safe.
func (s *Subscription) Stop() {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	s.stopLocked(nil)
}

func (s *Subscription) stopLocked(err error) {
	if s.stopped {
		return
	}
	s.stopped, s.err = true, err
	// Only per-consumer packet order matters. Fill the hole with the last
	// subscriber and clear the unused slot so a departed client's queue
	// can be collected even if no new connections arrive
	subs := s.bus.subscribers
	last := len(subs) - 1
	if s.index != last {
		subs[s.index] = subs[last]
		subs[s.index].index = s.index
	}
	subs[last] = nil
	s.bus.subscribers = subs[:last]
	s.index = -1
	close(s.done)
	// No new marker can register while we hold the bus write lock.
	// Existing senders can finish without it, including on a full queue
	s.barriers.Wait()
	close(s.items)
	for item := range s.items {
		if item.Barrier != nil {
			continue
		}
		s.abandoned++
		s.bus.abandoned.Add(1)
	}
}

// PauseDispatch waits for in-progress admission and fanout before an in-place upgrade.
// The returned release must be called if the exec fails
func (b *Bus) PauseDispatch() func() {
	b.dispatch.Lock()
	return b.dispatch.Unlock
}

// Barrier queues a local marker after earlier packets. A full queue must
// not prevent the departing consumer or any other session from stopping.
func (s *Subscription) Barrier(ctx context.Context, notify func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.bus.mu.RLock()
	if s.stopped {
		s.bus.mu.RUnlock()
		return net.ErrClosed
	}
	s.barriers.Add(1)
	s.bus.mu.RUnlock()
	defer s.barriers.Done()
	select {
	case s.items <- &Item{Barrier: notify}:
		return nil
	case <-s.done:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Check eligibility before accounting for queue space. Unrelated traffic
// must never evict a subscriber, even when its last slot is occupied
func (o *SubscriptionOptions) accepts(item *Item) bool {
	if o.ExcludeSession != 0 && item.Origin.Kind == Downstream && item.Origin.Session == o.ExcludeSession {
		return false
	}
	switch o.Feed {
	case AllPackets:
		return true
	case UniquePackets:
		return !item.Dupe
	case DuplicatePackets:
		return item.Dupe
	case RelayPackets:
		return item.RelayToServer()
	default:
		return false
	}
}

func (b *Bus) broadcast(item Item) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := 0; i < len(b.subscribers); {
		s := b.subscribers[i]
		if !s.options.accepts(&item) {
			i++
			continue
		}
		select {
		case s.items <- &item:
		default:
			s.dropped++
			b.dropped.Add(1)
			b.overflows.Add(1)
			if s.options.Policy != DropNewest {
				s.stopLocked(ErrOverflow)
				// The former last subscriber now owns this slot
				continue
			}
		}
		i++
	}
}
