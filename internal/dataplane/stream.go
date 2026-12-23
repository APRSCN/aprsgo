// Package dataplane owns packet distribution and process-wide deduplication.
package dataplane

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/parser"
)

// SourceKind identifies the side of the server that supplied a packet.
type SourceKind uint8

const (
	// Unknown identifies input that cannot be relayed to another server.
	Unknown SourceKind = iota
	// Downstream identifies local client and send-only input.
	Downstream
	// Upstream identifies a packet received from an uplink.
	Upstream
	// Peer identifies a packet received on a server peering link.
	Peer
)

// Origin separates transport identity from a client-supplied callsign.
// Session distinguishes TCP connections sharing a login; submits use zero.
type Origin struct {
	Kind    SourceKind
	Name    string
	Session uint64
}

var sessions atomic.Uint64

// ClientOrigin allocates a new local session identity even before login.
func ClientOrigin(login string) Origin {
	return Origin{Kind: Downstream, Name: login, Session: sessions.Add(1)}
}

// Item carries immutable packet data or a local delivery barrier.
type Item struct {
	// Barrier is local to a single subscription and never broadcast
	Barrier func()
	// ClientLine is the shared, read-only text representation with CRLF.
	// Each consumer must keep its queue budget and write state separate.
	ClientLine []byte
	Data       parser.Parsed
	Origin     Origin
	Dupe       bool
	Packet     *pb.ISPacket
}

// RelayToServer implements the Tier2 forwarding boundary shared by peers and
// uplinks: only a unique packet originating downstream may leave by either.
func (i Item) RelayToServer() bool { return !i.Dupe && i.Origin.Kind == Downstream }

// Default lives independently of any particular uplink or listener lifecycle.
var Default = NewBus(2048)

// Bus distributes admitted packets through bounded subscriber queues.
type Bus struct {
	dispatch    sync.RWMutex
	Receipts    is2.Tracker
	mu          sync.RWMutex
	subscribers []*Subscription
	dropped     atomic.Uint64
	abandoned   atomic.Uint64
	overflows   atomic.Uint64
	uniques     atomic.Uint64
	duplicates  atomic.Uint64
	bufferSize  int
	dupes       *historydb.DupeChecker
	igates      *historydb.HeardList
}

// NewBus creates a bus with at least one slot per queue and a fresh 30-second
// duplicate window.
func NewBus(bufferSize int) *Bus {
	return &Bus{bufferSize: max(bufferSize, 1), dupes: historydb.NewDupeChecker(30 * time.Second), igates: historydb.NewHeardListWithCapacity(time.Hour, 50000)}
}

// Publish accepts a packet after input validation and Q processing. Duplicate
// copies retain the processed path and are flagged for dupefeed consumers.
// Published packets and their nested values must not subsequently be mutated.
func (b *Bus) Publish(data parser.Parsed, origin Origin) (unique bool, err error) {
	return b.PublishReceived(data, origin, is2.Reception{Verified: pb.VerificationStatus_WEAK})
}

// PublishReceived applies receipt age checks before reserving a duplicate key.
// Packet metadata is immutable from this point forward.
func (b *Bus) PublishReceived(data parser.Parsed, origin Origin, rx is2.Reception) (bool, error) {
	// A restart snapshot must never include a reserved key for a packet
	// still waiting for fanout. Pause admission and distribution together.
	b.dispatch.RLock()
	defer b.dispatch.RUnlock()
	packet, err := b.Receipts.Record(config.Receipts(), origin.Name, data.Raw, rx, time.Now())
	if err != nil {
		return false, err
	}
	dupe, err := b.dupes.Seen(data.Raw)
	if err != nil {
		return false, err
	}
	b.observeIGate(&data)
	if dupe {
		packet.Type = pb.ISPacket_IS_PACKET_DUPLICATE
		b.duplicates.Add(1)
	}
	if !dupe {
		b.uniques.Add(1)
		recordPosition(&data)
	}
	// Encode the text feed once rather than allocating a copy for every
	// recipient. Binary streams retain the unprefixed packet
	line := data.Raw
	if dupe {
		line = "dup\t" + line
	}
	b.broadcast(Item{Data: data, Origin: origin, Dupe: dupe, Packet: packet, ClientLine: []byte(line + "\r\n")})
	return !dupe, nil
}

// Sweep expires unused duplicate keys and learned IGate calls.
func (b *Bus) Sweep() {
	b.dupes.Cleanup()
	b.igates.Cleanup()
}

func (b *Bus) observeIGate(p *parser.Parsed) {
	for i, hop := range p.Path {
		if len(hop) != 3 || hop[0] != 'q' {
			continue
		}
		if (hop[2] == 'R' || hop[2] == 'r') && i+1 < len(p.Path) {
			b.igates.Add(p.Path[i+1])
		}
		return
	}
}

// KnownIGate reports whether the call has recently supplied a qAR or qAr
// packet.
func (b *Bus) KnownIGate(call string) bool {
	return b.igates.Heard(call)
}

// IGateStats returns the current learned-station cache occupancy and limits.
func (b *Bus) IGateStats() historydb.CacheStats { return b.igates.Stats() }

// DupeStats returns the duplicate key count, capacity and rejection counters.
func (b *Bus) DupeStats() historydb.CacheStats { return b.dupes.Stats() }

func recordPosition(p *parser.Parsed) {
	if p.HasPosition && p.From != "" {
		historydb.Positions.Update(p.From, p.Lat, p.Lon)
	}
	if p.ObjectName != "" && p.HasPosition {
		historydb.Positions.Update(p.ObjectName, p.Lat, p.Lon)
	}
}
