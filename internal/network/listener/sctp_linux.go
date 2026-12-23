//go:build linux

package listener

import (
	"net"

	"github.com/APRSCN/aprsgo/internal/network/sctpstream"
)

func listenSCTP(addr string) (net.Listener, error) { return sctpstream.Listen(addr) }
func sctpSupported() bool                          { return true }
