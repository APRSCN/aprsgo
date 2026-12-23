//go:build unix

package process

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func openPID(path string) (*os.File, bool, error) {
	const flags = os.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK
	f, err := os.OpenFile(path, flags|os.O_CREATE|os.O_EXCL, 0644)
	if !errors.Is(err, os.ErrExist) {
		return f, false, err
	}
	f, err = os.OpenFile(path, flags, 0)
	return f, true, err
}

func lockPID(f *os.File, info os.FileInfo) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if st.Nlink != 1 || int(st.Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0 {
		return errors.New("unsafe PID file ownership or permissions")
	}
	if err := unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_WRLCK}); err != nil {
		if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EAGAIN) {
			return errPIDBusy
		}
		return fmt.Errorf("lock PID file: %w", err)
	}
	return nil
}

func stalePID(pid int) bool { return errors.Is(unix.Kill(pid, 0), unix.ESRCH) }
