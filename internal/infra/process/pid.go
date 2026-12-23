// Package process manages OS-level resources for the server process
package process

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
)

var errPIDBusy = errors.New("PID file belongs to another process")

// WritePID holds a lock until the returned cleanup function runs. Another
// process may have replaced the file, so cleanup checks its inode and contents.
func WritePID(path string, restarted bool) (func(), error) {
	if path == "" {
		return func() {}, nil
	}
	f, existing, err := openPID(path)
	if err != nil {
		return nil, fmt.Errorf("open PID file: %w", err)
	}
	established := false
	defer func() {
		if !established {
			_ = f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 24 {
		return nil, errors.New("invalid PID file")
	}
	if err = lockPID(f, info); err != nil {
		return nil, err
	}
	id := strconv.Itoa(os.Getpid())
	if existing {
		raw, err := io.ReadAll(io.LimitReader(f, 25))
		if err != nil {
			return nil, err
		}
		owner, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 32)
		if err != nil || owner <= 0 || restarted && int(owner) != os.Getpid() || !restarted && !stalePID(int(owner)) {
			return nil, errPIDBusy
		}
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		return nil, errPIDBusy
	}
	if _, err := f.WriteAt([]byte(id+"\n"), 0); err != nil {
		return nil, err
	}
	if err = f.Truncate(int64(len(id) + 1)); err != nil {
		return nil, err
	}
	established = true
	return sync.OnceFunc(func() {
		defer f.Close()
		current, err := os.Lstat(path)
		if err != nil || !os.SameFile(info, current) || current.Size() != int64(len(id)+1) {
			return
		}
		var buf [24]byte
		if n, err := f.ReadAt(buf[:len(id)+1], 0); err == nil && string(buf[:n]) == id+"\n" {
			_ = os.Remove(path)
		}
	}), nil
}
