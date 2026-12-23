//go:build !unix

package logger

import (
	"errors"
)

func openSyslog(string) (systemWriter, error) {
	return nil, errors.New("syslog unavailable on this platform")
}
