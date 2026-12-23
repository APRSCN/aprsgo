//go:build unix

package config

import (
	"os"
	"syscall"
)

var reloadSignals = []os.Signal{syscall.SIGHUP, syscall.SIGUSR1}
