package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"go.uber.org/zap"
)

// Only hot-swap a binary against the currently active configuration. A
// separate transactional reload can apply listener or identity changes
func restart(ctx context.Context, o options, current config.StaticConfig) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	exe, err := upgrade.Executable()
	if err != nil {
		return err
	}
	cfg, _, err := o.source.Read()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, cfg) {
		return errors.New("configuration changed on disk, reload before upgrading")
	}
	args := append(append([]string{}, os.Args[1:]...), "-y")
	check := exec.CommandContext(ctx, exe, args...)
	check.Stdin, check.Stdout, check.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := check.Run(); err != nil {
		return fmt.Errorf("replacement configuration check: %w", err)
	}
	// Stop the hub reader first, then park downstream readers and freeze
	// dispatch. The final relay barrier includes every earlier local packet
	feed, err := uplink.PauseRegional(ctx, current)
	if err != nil {
		return err
	}
	defer feed.Resume()
	sessions, release, err := listener.FreezeSessions(ctx)
	if err != nil {
		return err
	}
	defer release()
	sessions.Feed, err = feed.Capture(ctx)
	if err != nil {
		return err
	}
	if sessions.Feed != nil {
		defer sessions.Feed.File.Close()
	}
	return upgrade.Restart(ctx, exe, cfg.Server.RunDir, sessions)
}

// The acknowledgement contains aggregate counts only. Socket state is
// transferred privately and is never replayed from a persistent file
func acknowledgeRestart(dir string, restored, total int) error {
	logger.L.Info("In-place restart complete", zap.Int("restored", restored), zap.Int("transferred", total))
	if dir == "" {
		return nil
	}
	f, err := os.CreateTemp(dir, ".aprsgo-ack-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(struct {
		PID         int `json:"pid"`
		Restored    int `json:"restored"`
		Transferred int `json:"transferred"`
	}{os.Getpid(), restored, total})
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "liveupgrade.json.old"))
}
