package app

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/APRSCN/aprsgo/internal/assets"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/infra/process"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"go.uber.org/zap"
)

func serve(o options, files fs.FS) error {
	defer upgrade.CleanupChild()
	if err := upgrade.PrepareChild(); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	upgradeChan := make(chan os.Signal, 1)
	defer signal.Stop(upgradeChan)
	if sig := upgradeSignal(); sig != nil {
		signal.Notify(upgradeChan, sig)
	}

	if o.source.Path == "" {
		if err := assets.Install(files); err != nil {
			return fmt.Errorf("initialise working directory: %w", err)
		}
	}

	if err := config.Init(o.source); err != nil {
		return err
	}

	if err := process.EnsureFileLimit(config.Get().Server.FileLimit); err != nil {
		return err
	}
	configureWorkers()
	inherited := upgrade.TakeSessions()
	if inherited != nil {
		defer inherited.Close()
	}
	cfg := config.Get()
	if o.source.LogDir != "" && cfg.Log.Output == "file" {
		if err := os.MkdirAll(o.source.LogDir, 0750); err != nil {
			return fmt.Errorf("create log directory: %w", err)
		}
	}
	if o.pidFile == "" && cfg.DirectiveMode && o.source.LogDir != "" {
		o.pidFile = filepath.Join(o.source.LogDir, cfg.Log.Name+".pid")
	}
	removePID, err := process.WritePID(o.pidFile, inherited != nil)
	if err != nil {
		return err
	}
	defer removePID()
	if err := logger.Init(); err != nil {
		return err
	}
	defer logger.Cleanup()

	var feed *upgrade.Feed
	if inherited != nil {
		feed = inherited.Feed
	}
	dashboard, err := assets.Dashboard(files, cfg.DirectiveMode)
	if err != nil {
		return err
	}
	runtime, err := startServices(dashboard, feed)
	if err != nil {
		return err
	}
	defer runtime.Stop()

	var restored, total int
	if inherited != nil {
		total = len(inherited.Files)
		restored, err = listener.RestoreSessions(inherited)
		if err != nil {
			return err
		}
	}
	if err := upgrade.NotifyReady(ctx); err != nil {
		return err
	}
	logReadiness()
	if inherited != nil {
		if err := acknowledgeRestart(config.Get().Server.RunDir, restored, total); err != nil {
			logger.L.Warn("Cannot publish restart acknowledgement", zap.Error(err))
		}
	}

	return runtime.serveSignals(ctx, o, upgradeChan)
}

// Continue serving after a failed upgrade until the replacement is ready
func (runtime *serverRuntime) serveSignals(ctx context.Context, o options, upgradeChan <-chan os.Signal) error {
	for {
		select {
		case sig := <-upgradeChan:
			logger.L.Info("received upgrade signal", zap.Any("signal", sig))
			if !upgrade.Supported() {
				logger.L.Warn("ignoring unsupported live upgrade on this platform")
				continue
			}
			pid, err := performUpgrade(ctx, o)
			if err != nil {
				logger.L.Error("live upgrade failed, continuing to run", zap.Error(err))
				continue
			}
			logger.L.Info("replacement ready, closing parent sessions and exiting",
				zap.Int("child_pid", pid))
			return nil
		case <-runtime.http.Done():
			if err := runtime.http.Err(); err != nil {
				return fmt.Errorf("HTTP server stopped: %w", err)
			}
			return fmt.Errorf("HTTP server stopped unexpectedly")
		case <-ctx.Done():
			logger.L.Info("received shutdown signal")
			return nil
		}
	}
}

func performUpgrade(ctx context.Context, o options) (int, error) {
	release := config.FreezeReload()
	defer release()
	current := config.Get()
	if current.DirectiveMode || current.Tier2 || o.pidFile != "" {
		return 0, restart(ctx, o, current)
	}
	return upgrade.PerformContext(ctx)
}
