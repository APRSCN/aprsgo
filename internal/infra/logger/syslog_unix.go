//go:build unix

package logger

import (
	"log/syslog"
)

func openSyslog(name string) (systemWriter, error) {
	return syslog.New(syslog.LOG_DAEMON|syslog.LOG_INFO, name)
}
