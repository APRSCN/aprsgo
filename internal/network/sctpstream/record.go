package sctpstream

import (
	"bytes"
	"encoding/binary"

	"github.com/APRSCN/aprsgo/internal/is2"
)

// State holds the unconsumed part of a record and association state for a
// local in-place restart. The socket itself stays in the kernel.
type State struct {
	Unread     []byte `json:"unread,omitempty"`
	Discarding bool   `json:"discarding,omitempty"`
	Unordered  bool   `json:"unordered,omitempty"`
}

// completeRecord preserves only entire lines and IS2 frames in one SCTP
// message. An upgrade may put the first frame after plaintext login lines.
// Unordered delivery makes it unsafe to join fragments across messages
func completeRecord(data []byte) (int, error) {
	offset := 0
	for offset < len(data) {
		rest := data[offset:]
		if rest[0] != is2.STX {
			i := bytes.IndexAny(rest, "\r\n")
			if i < 0 {
				break
			}
			offset += i + 1
			continue
		}
		if len(rest) < 4 {
			break
		}
		size := int(binary.BigEndian.Uint16(rest[2:])) + 5
		if rest[1] != 0 || size < 9 || size > is2.MaxFrame {
			return 0, is2.ErrFrame
		}
		if len(rest) < size {
			break
		}
		if rest[size-1] != is2.ETX {
			return 0, is2.ErrFrame
		}
		offset += size
	}
	return offset, nil
}
