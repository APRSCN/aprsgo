//go:build unix

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/upgrade"
)

// Reconstruct only recognised flags. Detachment happens once, and an exec
// within a jail must not try to chroot or change credentials a second time.
func (o options) serviceArgs() []string {
	var args []string
	for _, p := range [][2]string{{"-c", o.source.Path}, {"-n", o.source.LogName}, {"-o", o.source.LogOutput}, {"-e", o.source.LogLevel}, {"-r", o.source.LogDir}, {"-p", o.pidFile}, {"-t", o.root}, {"-u", o.user}} {
		if p[1] != "" {
			args = append(args, p[0], p[1])
		}
	}
	if o.source.NoIS2 {
		args = append(args, "-no-is2")
	}
	if o.source.Tier2 {
		args = append(args, "-tier2")
	}
	return args
}

func detach(o options) error {
	exe, err := upgrade.Executable()
	if err != nil {
		return err
	}
	if o.source.LogOutput == "" {
		o.source.LogOutput = "file"
	}
	if o.source.LogDir == "" {
		o.source.LogDir = "."
	}
	if o.pidFile == "" {
		name := o.source.LogName
		if name == "" {
			name = config.DirectiveLogName
		}
		o.pidFile = filepath.Join(o.source.LogDir, name+".pid")
	}
	parent, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	return upgrade.StartDaemon(ctx, exe, append([]string{exe}, o.serviceArgs()...))
}

type account struct {
	uid, gid int
	groups   []int
}

func lookupAccount(name string) (account, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return account{}, fmt.Errorf("look up service account: %w", err)
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil || uid <= 0 {
		return account{}, errors.New("service account must have a non-root UID")
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil || gid < 0 {
		return account{}, errors.New("invalid service group")
	}
	a := account{uid: uid, gid: gid}
	groups, err := u.GroupIds()
	if err != nil {
		return account{}, fmt.Errorf("look up service groups: %w", err)
	}
	for _, s := range groups {
		id, err := strconv.Atoi(s)
		if err != nil || id < 0 {
			return account{}, errors.New("invalid supplementary group")
		}
		a.groups = append(a.groups, id)
	}
	return a, nil
}

func relativeToRoot(root, path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return path
	}
	return "/" + rel
}

func enterServiceAccount(o *options) error {
	if o.user == "" {
		if o.root != "" {
			return errors.New("chroot requires an unprivileged account specified by -u")
		}
		return nil
	}
	account, err := lookupAccount(o.user)
	if err != nil {
		return err
	}
	exe, err := upgrade.Executable()
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		if o.root != "" || os.Getuid() != account.uid || os.Geteuid() != account.uid {
			return errors.New("cannot switch service identity as this user")
		}
	} else {
		// Resolve supplementary groups before changing the root. Drop privileges
		// permanently before opening any application configuration or network socket.
		if err = syscall.Setgroups(account.groups); err != nil {
			return fmt.Errorf("set service groups: %w", err)
		}
		if o.root != "" {
			root, err := filepath.Abs(o.root)
			if err != nil {
				return err
			}
			root, err = filepath.EvalSymlinks(root)
			if err != nil {
				return err
			}
			if err = syscall.Chroot(root); err != nil {
				return fmt.Errorf("enter service root: %w", err)
			}
			if err = os.Chdir("/"); err != nil {
				return err
			}
			exe = relativeToRoot(root, exe)
			o.source.Path = relativeToRoot(root, o.source.Path)
			o.source.LogDir = relativeToRoot(root, o.source.LogDir)
			o.pidFile = relativeToRoot(root, o.pidFile)
		}
		if err = syscall.Setgid(account.gid); err != nil {
			return fmt.Errorf("set service GID: %w", err)
		}
		if err = syscall.Setuid(account.uid); err != nil {
			return fmt.Errorf("set service UID: %w", err)
		}
		if os.Getuid() != account.uid || os.Geteuid() != account.uid || os.Getgid() != account.gid || os.Getegid() != account.gid {
			return errors.New("service identity change incomplete")
		}
	}
	o.root, o.user = "", ""
	os.Args = append([]string{exe}, o.serviceArgs()...)
	return nil
}
