//go:build !linux

// Package sctpstream provides a Linux-only SCTP transport.
package sctpstream

import (
	"context"
	"errors"
	"net"
	"os"
)

var errUnsupported = errors.New("SCTP is only supported on Linux")

// Dial reports that SCTP is unavailable on this platform.
func Dial(context.Context, string, string, string) (net.Conn, error) { return nil, errUnsupported }

// Unordered reports that SCTP is unavailable on this platform.
func Unordered(net.Conn) error { return errUnsupported }

// FileConn reports that SCTP cannot be restored on this platform.
func FileConn(*os.File, State) (net.Conn, error) { return nil, errUnsupported }
