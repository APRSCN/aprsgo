//go:build unix

package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

const envReadyFD = "APRSGO_UPGRADE_READY_FD"
const envActivateFD = "APRSGO_UPGRADE_ACTIVATE_FD"

var childOnce sync.Once
var childState *childHandoff
var childError error

type childHandoff struct {
	ready, activate *os.File
	active          chan struct{}
	closeOnce       sync.Once
}

func prepareChild() error {
	childOnce.Do(func() {
		if childError = readRestart(); childError != nil {
			return
		}
		ready, activate := os.Getenv(envReadyFD), os.Getenv(envActivateFD)
		if ready == "" && activate == "" {
			return
		}
		r, e1 := strconv.Atoi(ready)
		a, e2 := strconv.Atoi(activate)
		if e1 != nil || e2 != nil || r < 3 || a < 3 || r == a {
			childError = errors.New("invalid upgrade IPC descriptors")
			return
		}
		childState = &childHandoff{ready: os.NewFile(uintptr(r), "upgrade-ready"), activate: os.NewFile(uintptr(a), "upgrade-activate"), active: make(chan struct{})}
	})
	return childError
}

func waitActive(stop <-chan struct{}) error {
	if err := prepareChild(); err != nil {
		return err
	}
	if restartReady != nil {
		select {
		case <-restartReady:
			return nil
		case <-stop:
			return net.ErrClosed
		}
	}
	if childState == nil {
		return nil
	}
	select {
	case <-childState.active:
		return nil
	case <-stop:
		return net.ErrClosed
	}
}

func discardInherited() {
	mu.Lock()
	defer mu.Unlock()
	parseInherited()
	for key, f := range inheritedMap {
		_ = f.Close()
		delete(inheritedMap, key)
	}
}

func cleanupChild() {
	discardInherited()
	if childState != nil {
		childState.closeOnce.Do(func() { _ = childState.ready.Close(); _ = childState.activate.Close() })
	}
}

func notifyReady(ctx context.Context) error {
	if err := prepareChild(); err != nil {
		return err
	}
	discardInherited()
	if restartReady != nil {
		close(restartReady)
	}
	if childState == nil {
		return nil
	}
	defer cleanupChild()
	stop := context.AfterFunc(ctx, cleanupChild)
	defer stop()
	if _, err := childState.ready.Write([]byte{'R'}); err != nil {
		return fmt.Errorf("notify parent: %w", err)
	}
	if err := readMarker(childState.activate, 'G'); err != nil {
		return fmt.Errorf("parent did not activate replacement: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	close(childState.active)
	if _, err := childState.ready.Write([]byte{'A'}); err != nil {
		return fmt.Errorf("acknowledge activation: %w", err)
	}
	return nil
}

func readMarker(reader io.Reader, expected byte) error {
	var marker [1]byte
	if _, err := io.ReadFull(reader, marker[:]); err != nil {
		return err
	}
	if marker[0] != expected {
		return fmt.Errorf("unexpected upgrade marker %q", marker[0])
	}
	return nil
}

// Capture the invocation before an operator can move the release symlink.
// A caller-supplied argv[0] must name our running image at startup. Never
// search PATH again on a signal, even after a change of working directory
var launchArg, launchPath = initialInvocation(os.Args)

func initialInvocation(args []string) (string, string) {
	if len(args) == 0 || !strings.ContainsRune(args[0], filepath.Separator) {
		return "", ""
	}
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	path, err := filepath.Abs(args[0])
	if err != nil {
		return "", ""
	}
	original, err := os.Stat(exe)
	if err != nil {
		return "", ""
	}
	if st, err := os.Stat(path); err != nil || !os.SameFile(st, original) {
		return "", ""
	}
	return args[0], path
}

// Executable returns the verified launch path so an atomic change of a
// release symlink selects the replacement. A chroot may lack procfs. Its
// launcher rewrites argv[0] to the absolute in-jail name before dropping
// privileges. Failure to locate either image returns the OS lookup error.
func Executable() (string, error) {
	if len(os.Args) > 0 && launchPath != "" && os.Args[0] == launchArg {
		return launchPath, nil
	}
	exe, err := os.Executable()
	if err != nil && len(os.Args) > 0 && filepath.IsAbs(os.Args[0]) {
		if st, e := os.Stat(os.Args[0]); e == nil && st.Mode().IsRegular() {
			return os.Args[0], nil
		}
	}
	return exe, err
}

// StartDaemon starts a new Unix session without inheriting the terminal.
// It returns only after the child has opened and activated its local sockets.
func StartDaemon(ctx context.Context, executable string, args []string) error {
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer null.Close()
	proc, err := launch(ctx, executable, args, nil, nil, &os.ProcAttr{Files: []*os.File{null, null, null}, Sys: &syscall.SysProcAttr{Setsid: true}})
	if err != nil {
		return err
	}
	return proc.Release()
}

func perform(ctx context.Context) (int, error) {
	exe, err := Executable()
	if err != nil {
		return 0, err
	}
	proc, err := startReplacement(ctx, exe, os.Args)
	if err != nil {
		return 0, err
	}
	pid := proc.Pid
	_ = proc.Release()
	return pid, nil
}

// startReplacement owns the child until activation succeeds. Every failure
// kills and reaps it, while all parent listening sockets remain untouched.
func startReplacement(ctx context.Context, executable string, args []string) (_ *os.Process, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	keys, files, err := duplicateSockets()
	if err != nil {
		return nil, err
	}
	defer closeFiles(files)
	if len(files) == 0 {
		return nil, errors.New("no listening sockets registered for handoff")
	}
	return launch(ctx, executable, args, keys, files, &os.ProcAttr{Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
}

func launch(ctx context.Context, executable string, args, keys []string, files []*os.File, attr *os.ProcAttr) (_ *os.Process, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer readyR.Close()
	defer readyW.Close()
	activateR, activateW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer activateR.Close()
	defer activateW.Close()
	env := make([]string, 0, len(os.Environ())+3)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, envManifest+"=") && !strings.HasPrefix(e, envFDList+"=") && !strings.HasPrefix(e, envReadyFD+"=") && !strings.HasPrefix(e, envActivateFD+"=") {
			env = append(env, e)
		}
	}
	env = append(env, envFDList+"="+strings.Join(keys, ","), envReadyFD+"="+strconv.Itoa(3+len(files)), envActivateFD+"="+strconv.Itoa(4+len(files)))
	attr.Env = env
	attr.Files = append(attr.Files, files...)
	attr.Files = append(attr.Files, readyW, activateR)
	proc, err := os.StartProcess(executable, args, attr)
	if err != nil {
		return nil, fmt.Errorf("start replacement: %w", err)
	}
	defer func() {
		if err != nil {
			_ = proc.Kill()
			_, _ = proc.Wait()
		}
	}()
	_ = readyW.Close()
	_ = activateR.Close()
	stop := context.AfterFunc(ctx, func() { _ = readyR.Close(); _ = activateW.Close() })
	defer stop()
	if err = readMarker(readyR, 'R'); err != nil {
		return nil, fmt.Errorf("replacement readiness: %w", err)
	}
	if _, err = activateW.Write([]byte{'G'}); err != nil {
		return nil, err
	}
	if err = readMarker(readyR, 'A'); err != nil {
		return nil, fmt.Errorf("replacement activation: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return proc, nil
}
