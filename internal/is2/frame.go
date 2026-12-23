// Package is2 implements the bounded APRS-IS binary framing and link protocol.
package is2

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"google.golang.org/protobuf/proto"
)

const (
	// STX is the first byte of a binary IS2 frame.
	STX = 0x02
	// ETX terminates the binary frame after the protobuf payload.
	ETX = 0x03
	// MaxFrame bounds the entire frame including the header and terminator.
	MaxFrame = 4096
	header   = 4
	overhead = header + 1
	minBody  = 4
	// Hello offers the version 1 upgrade before a text login.
	Hello = "#is2 hello v=1"
)

// ErrFrame marks invalid delimiters, size or protobuf data.
var ErrFrame = errors.New("invalid IS2 frame")

// Upgrade reports whether a pre-login hello offers version 1.
func Upgrade(line string) bool {
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[0] != "#is2" || fields[1] != "hello" {
		return false
	}
	for _, field := range fields[2:] {
		if versions, ok := strings.CutPrefix(field, "v="); ok {
			for _, v := range strings.Split(versions, ",") {
				if v == "1" {
					return true
				}
			}
		}
	}
	return false
}

// Marshal encodes one complete frame, including both delimiters.
func Marshal(m *pb.IS2Message) ([]byte, error) {
	size := proto.Size(m)
	if size < minBody || size > MaxFrame-overhead {
		return nil, ErrFrame
	}
	data := make([]byte, header, size+overhead)
	data[0] = STX
	binary.BigEndian.PutUint16(data[2:], uint16(size))
	data, err := proto.MarshalOptions{}.MarshalAppend(data, m)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFrame, err)
	}
	return append(data, ETX), nil
}

// Read consumes exactly one frame. Framing errors are terminal on streams.
func Read(r io.Reader) (*pb.IS2Message, error) {
	m, _, err := ReadPartial(r)
	return m, err
}

// ReadPartial retains consumed bytes if a read is interrupted for an upgrade
func ReadPartial(r io.Reader) (*pb.IS2Message, []byte, error) {
	var h [header]byte
	if n, err := io.ReadFull(r, h[:]); err != nil {
		return nil, h[:n], err
	}
	size := int(binary.BigEndian.Uint16(h[2:]))
	if h[0] != STX || h[1] != 0 || size < minBody || size > MaxFrame-overhead {
		return nil, nil, ErrFrame
	}
	data := make([]byte, size+1)
	if n, err := io.ReadFull(r, data); err != nil {
		return nil, append(h[:], data[:n]...), err
	}
	if data[size] != ETX {
		return nil, nil, ErrFrame
	}
	m := new(pb.IS2Message)
	if err := (proto.UnmarshalOptions{DiscardUnknown: true, RecursionLimit: 12}).Unmarshal(data[:size], m); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrFrame, err)
	}
	return m, nil, nil
}

// Ping builds an IS2 request or a reply with the original opaque payload.
func Ping(kind pb.IS2KeepalivePing_PingType, id uint32, data []byte) *pb.IS2Message {
	return &pb.IS2Message{Type: pb.IS2Message_KEEPALIVE_PING, KeepalivePing: &pb.IS2KeepalivePing{PingType: kind, RequestId: id, RequestData: data}}
}

// Batch groups complete packets for one stream. The owner flushes the last
// frame at the end of every delivery round, even on an idle feed.
type Batch struct {
	packets []*pb.ISPacket
	bytes   int
}

// Add appends one packet after flushing a full frame when needed.
func (b *Batch) Add(p *pb.ISPacket, send func(*pb.IS2Message) error) error {
	size := proto.Size(p) + 4
	if b.bytes+size > 1200 || len(b.packets) >= 20 {
		if err := b.Flush(send); err != nil {
			return err
		}
	}
	b.packets = append(b.packets, p)
	b.bytes += size
	return nil
}

// Flush hands the current frame to the sender and clears the pending group.
func (b *Batch) Flush(send func(*pb.IS2Message) error) error {
	if len(b.packets) == 0 {
		return nil
	}
	m := &pb.IS2Message{Type: pb.IS2Message_IS_PACKET, IsPacket: b.packets}
	b.packets = nil
	b.bytes = 0
	return send(m)
}
