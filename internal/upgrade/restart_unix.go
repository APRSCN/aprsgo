//go:build unix

package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var restartReady chan struct{}

const (
	envManifest    = "APRSGO_RESTART_FD"
	restartVersion = 1
	manifestLimit  = 128 << 20
)

// The manifest lives in an unlinked 0600 file. Do not put client addresses,
// filters, pending input or secrets in argv, the environment or run logs
type descriptorManifest struct {
	Version   int             `json:"version"`
	PID       int             `json:"pid"`
	Listeners map[string]int  `json:"listeners"`
	Clients   []int           `json:"clients"`
	State     json.RawMessage `json:"state"`
	Hub       int             `json:"hub,omitempty"`
	HubState  json.RawMessage `json:"hub_state,omitempty"`
}

func restart(ctx context.Context, executable, runDir string, s Sessions) error {
	keys, files, err := duplicateSockets()
	if err != nil {
		return err
	}
	defer closeFiles(files)
	if len(files) == 0 {
		return errors.New("no listening sockets for restart")
	}

	f, err := os.CreateTemp(runDir, ".aprsgo-restart-*")
	if err != nil {
		return fmt.Errorf("create restart state: %w", err)
	}
	defer f.Close()
	if err = os.Remove(f.Name()); err != nil {
		return err
	}
	m := descriptorManifest{Version: restartVersion, PID: os.Getpid(), Listeners: make(map[string]int, len(keys)), State: s.State}
	for i, k := range keys {
		m.Listeners[k] = int(files[i].Fd())
	}
	for _, client := range s.Files {
		m.Clients = append(m.Clients, int(client.Fd()))
	}
	if s.Feed != nil {
		m.Hub, m.HubState = int(s.Feed.File.Fd()), s.Feed.State
	}
	if err = json.NewEncoder(f).Encode(m); err != nil {
		return err
	}
	n, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if n > manifestLimit {
		return errors.New("restart state exceeds size limit")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	env := make([]string, 0, len(os.Environ())+1)
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		switch key {
		case envManifest, envFDList, envReadyFD, envActivateFD:
			continue
		}
		env = append(env, v)
	}
	env = append(env, envManifest+"="+strconv.Itoa(int(f.Fd())))
	pass := append([]*os.File{f}, files...)
	pass = append(pass, s.Files...)
	if s.Feed != nil {
		pass = append(pass, s.Feed.File)
	}
	// Prevent an unrelated fork from inheriting descriptors in this window
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
	defer func() {
		for _, file := range pass {
			syscall.CloseOnExec(int(file.Fd()))
		}
	}()
	for _, file := range pass {
		if _, err = unix.FcntlInt(file.Fd(), unix.F_SETFD, 0); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return syscall.Exec(executable, os.Args, env)
}

func readRestart() error {
	raw, ok := os.LookupEnv(envManifest)
	if !ok {
		return nil
	}
	if err := os.Unsetenv(envManifest); err != nil {
		return err
	}
	fd, err := strconv.Atoi(raw)
	if err != nil || fd < 3 || os.Getenv(envReadyFD) != "" || os.Getenv(envFDList) != "" || os.Getenv(envActivateFD) != "" {
		return errors.New("invalid restart environment")
	}
	f := os.NewFile(uintptr(fd), "restart-manifest")
	if f == nil {
		return errors.New("invalid restart file")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > manifestLimit {
		return errors.New("invalid restart state file")
	}
	var m descriptorManifest
	if err = json.NewDecoder(io.LimitReader(f, manifestLimit)).Decode(&m); err != nil {
		return fmt.Errorf("decode restart state: %w", err)
	}
	if m.Version != restartVersion || m.PID != os.Getpid() || len(m.Listeners) == 0 {
		return errors.New("incompatible restart state")
	}
	seen := map[int]bool{fd: true}
	take := func(n int, name string) (*os.File, error) {
		if n < 3 || seen[n] {
			return nil, errors.New("invalid or duplicate inherited socket")
		}
		seen[n] = true
		if _, err := unix.FcntlInt(uintptr(n), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			return nil, err
		}
		file := os.NewFile(uintptr(n), name)
		if file == nil {
			return nil, errors.New("invalid inherited socket")
		}
		return file, nil
	}
	sessions := &Sessions{State: m.State}
	if m.Hub != 0 || len(m.HubState) != 0 {
		if len(m.HubState) == 0 {
			return errors.New("missing inherited hub state")
		}
		file, err := take(m.Hub, "regional-hub")
		if err != nil {
			return err
		}
		sessions.Feed = &Feed{File: file, State: m.HubState}
	}
	for _, n := range m.Clients {
		file, err := take(n, "client")
		if err != nil {
			sessions.Close()
			return err
		}
		sessions.Files = append(sessions.Files, file)
	}
	mu.Lock()
	defer mu.Unlock()
	parseInherited()
	for key, n := range m.Listeners {
		file, err := take(n, key)
		if err != nil {
			sessions.Close()
			return err
		}
		inheritedMap[key] = file
	}
	restartReady = make(chan struct{})
	incomingSessions = sessions
	return nil
}
