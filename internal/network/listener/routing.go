package listener

import (
	"strings"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
	"github.com/APRSCN/aprsutils/parser"
)

// runDelivery owns this session's data-plane subscription and delivery order.
func (c *clientSession) runDelivery() {
	defer c.wg.Done()
	defer func() {
		if c.subscription != nil && c.subscription.Err() != nil {
			c.noteClose(c.subscription.Err().Error())
		}
		c.Close()
	}()
	var batch is2.Batch
	// Only this worker uses the snapshot, and filter evaluation is
	// synchronous. Reuse it across publications without copying the
	// parsed packet or retaining another client's routing state.
	snap := new(deliverState)
	for data := range c.subscription.Items() {
		if data.Barrier != nil {
			if err := batch.Flush(c.sendFrame); err != nil {
				c.noteClose(err.Error())
				return
			}
			data.Barrier()
			continue
		}
		// Release the session lock before matching and queue admission.
		// History lookups and output admission have their own locks.
		c.mu.Lock()
		*snap = deliverState{
			loggedIn:       c.loggedIn,
			connected:      c.conn != nil,
			callSign:       c.callSign,
			mode:           c.mode,
			dupefeed:       c.dupefeed,
			compiledFilter: c.compiledFilter,
			position:       c.position, positionKnown: c.positionKnown,
		}
		conn := c.conn
		c.mu.Unlock()

		if stream, ok := conn.(interface{ ReadyForData() (bool, error) }); ok && snap.loggedIn {
			ready, err := stream.ReadyForData()
			if err != nil {
				c.noteClose(err.Error())
				return
			}
			if !ready {
				continue
			}
		}
		if !snap.loggedIn || !snap.connected || (data.Origin.Kind == dataplane.Downstream && data.Origin.Session == c.origin.Session) {
			continue
		}

		if c.binary.Load() {
			if err := c.deliverIS2(&batch, snap, data); err != nil {
				c.noteClose(err.Error())
				return
			}
			continue
		}

		if snap.dupefeed != data.Dupe {
			continue
		}
		switch snap.mode {
		case client.Fullfeed:
			_ = c.enqueue(outputLine{wire: data.ClientLine})
		case client.IGate:
			_ = c.deliverPacket(snap, data)
		}
	}
}

func (c *clientSession) deliverIS2(batch *is2.Batch, snap *deliverState, data *dataplane.Item) error {
	if snap.dupefeed == data.Dupe && (snap.mode == client.Fullfeed || c.shouldDeliver(snap, &data.Data)) {
		packet := is2.PublicPacket(data.Packet)
		message := snap.mode == client.IGate && c.messageRouted(snap, &data.Data)
		if message {
			if err := batch.Flush(c.sendFrame); err != nil {
				return err
			}
			m := &pb.IS2Message{Type: pb.IS2Message_IS_PACKET, IsPacket: []*pb.ISPacket{packet}}
			c.sendMu.Lock()
			err := c.enqueueIS2(m, true)
			c.sendMu.Unlock()
			if err != nil {
				return err
			}
			if c.courtesy != nil && data.Data.From != "" {
				c.courtesy.Add(data.Data.From)
			}
		} else {
			if err := batch.Add(packet, c.sendFrame); err != nil {
				return err
			}
			if snap.mode == client.IGate && c.isCourtesy(&data.Data) {
				c.courtesy.Take(data.Data.From)
			}
		}
	}
	if len(c.subscription.Items()) == 0 {
		return batch.Flush(c.sendFrame)
	}
	return nil
}

// deliverState copies routing fields under c.mu. Compiled filters are immutable.
type deliverState struct {
	loggedIn       bool
	connected      bool
	callSign       string
	mode           client.Mode
	dupefeed       bool
	compiledFilter *filter.Filter
	position       filter.Position
	positionKnown  bool
}

// shouldDeliver is a decision only; queue admission owns courtesy reservations.
func (c *clientSession) shouldDeliver(snap *deliverState, pkt *parser.Parsed) bool {
	if c.messageRouted(snap, pkt) || c.isCourtesy(pkt) {
		return true
	}
	if c.heard != nil && hasInternetPath(pkt.Path) && c.heard.Heard(pkt.From) {
		return true
	}
	return c.passesFilter(snap, pkt)
}

func (c *clientSession) isCourtesy(pkt *parser.Parsed) bool {
	return pkt.HasPosition && pkt.PacketType.Has(parser.TypePosition|parser.TypeObject|parser.TypeItem) &&
		c.courtesy != nil && pkt.From != "" && c.courtesy.Heard(pkt.From)
}

// deliverPacket runs on the single distribution consumer. Reservations follow
// the accepted FIFO order: a queued message permits one queued position. A
// failed write ends the session, so later reservations cannot escape it.
func (c *clientSession) deliverPacket(snap *deliverState, item *dataplane.Item) error {
	pkt := &item.Data
	if !c.shouldDeliver(snap, pkt) {
		return nil
	}
	message := c.messageRouted(snap, pkt)
	if err := c.enqueue(outputLine{wire: item.ClientLine, message: message}); err != nil {
		return err
	}
	if message && c.courtesy != nil && pkt.From != "" {
		c.courtesy.Add(pkt.From)
	} else if c.isCourtesy(pkt) {
		c.courtesy.Take(pkt.From)
	}
	return nil
}

func hasInternetPath(path []string) bool {
	for _, hop := range path {
		if len(hop) == 3 && hop[0] == 'q' {
			break
		}
		if hop == "TCPIP*" {
			return true
		}
	}
	return false
}

// messageRouted reports whether pkt is a message whose addressee is either
// this client's own login or a station it has recently heard, in which case
// the message should be delivered regardless of the client's filter.
func (c *clientSession) messageRouted(snap *deliverState, pkt *parser.Parsed) bool {
	if !pkt.PacketType.Has(parser.TypeMessage) || pkt.Addressee == "" {
		return false
	}
	addr := strings.ToUpper(strings.TrimSpace(pkt.Addressee))
	if addr == "" {
		return false
	}
	if snap.callSign != "" && strings.EqualFold(addr, snap.callSign) {
		return true
	}
	return c.heard != nil && c.heard.Heard(addr)
}

// passesFilter applies the effective filter for a client-mode connection. A
// listener-level filter (configured on the port) takes precedence over the
// client's own filter when it explicitly accepts or rejects a packet.
// Position-dependent rules also consult shared history through the snapshot.
func (c *clientSession) passesFilter(snap *deliverState, pkt *parser.Parsed) bool {
	if l := c.listenerConfig; l != nil && l.compiledFilter != nil {
		if decision := l.compiledFilter.Decide(pkt, snap); decision != filter.NoMatch {
			return decision == filter.Accept
		}
	}
	if snap.compiledFilter != nil {
		return snap.compiledFilter.Match(pkt, snap)
	}
	return false
}
