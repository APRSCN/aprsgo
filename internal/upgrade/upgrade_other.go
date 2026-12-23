//go:build !unix

package upgrade

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
)

// On platforms without file-descriptor passing, sockets are always bound fresh
// and live upgrade is unavailable.

func supported() bool { return false }

func listenTCP(addr string) (net.Listener, error) {
	return net.Listen(networkFor("tcp", addr), addr)
}

func listenUDP(addr string) (*UDPConn, error) {
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP(networkFor("udp", addr), udpAddr)
	if err != nil {
		return nil, err
	}
	return &UDPConn{UDPConn: conn}, nil
}

func perform(context.Context) (int, error) {
	return 0, errors.New("live upgrade is not supported on this platform")
}

func prepareChild() error               { return nil }
func notifyReady(context.Context) error { return nil }
func cleanupChild()                     {}
func waitActive(<-chan struct{}) error  { return nil }
func cloneTCP(string, net.Listener) (net.Listener, error) {
	return nil, errors.New("socket duplication unsupported on this platform")
}
func cloneUDP(string, *UDPConn) (*UDPConn, error) {
	return nil, errors.New("socket duplication unsupported on this platform")
}

func restart(context.Context, string, string, Sessions) error {
	return errors.New("in-place restart is not supported on this platform")
}

// DuplicateSocket reports that this platform cannot pass live sockets.
func DuplicateSocket(syscall.Conn) (*os.File, error) {
	return nil, errors.New("socket duplication unsupported on this platform")
}

// Executable reports the current executable path.
func Executable() (string, error) { return os.Executable() }
