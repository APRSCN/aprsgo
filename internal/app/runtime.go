package app

import (
	"io/fs"
	"runtime"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/handler"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/cron"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/peer"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsgo/internal/system"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"go.uber.org/zap"
)

// serverRuntime owns the process-wide services. Each successful start adds a
// cleanup action; startup failure and normal exit use the same reverse order.
// Configuration and logging are prepared by serve before services are started.
type serverRuntime struct {
	http    *handler.HTTPServer
	cleanup []func()
	stop    sync.Once
}

func startServices(webFS fs.FS, feed *upgrade.Feed) (runtime *serverRuntime, err error) {
	r := &serverRuntime{}
	defer func() {
		if err != nil {
			r.Stop()
		}
	}()
	configureHistory()
	system.Init()
	r.cleanup = append(r.cleanup, system.Stop)
	// In a handoff child, outgoing links wait for activation. Their statistics
	// and managers must exist before the local HTTP service becomes visible.
	if err = uplink.StartWithFeed(feed); err != nil {
		return nil, err
	}
	r.cleanup = append(r.cleanup, uplink.Stop)
	if err = listener.Init(); err != nil {
		return nil, err
	}
	r.cleanup = append(r.cleanup, listener.Stop)
	if err = peer.Init(); err != nil {
		return nil, err
	}
	r.cleanup = append(r.cleanup, peer.Stop)
	cron.Init()
	r.cleanup = append(r.cleanup, cron.Stop)
	if r.http, err = handler.Run(webFS); err != nil {
		return nil, err
	}
	r.cleanup = append(r.cleanup, func() {
		if err := r.http.Shutdown(5 * time.Second); err != nil {
			logger.L.Error("HTTP shutdown failed", zap.Error(err))
		}
	})
	config.RegisterPrepareHook(listener.PrepareReload)
	config.RegisterPrepareHook(peer.PrepareReload)
	config.RegisterPrepareHook(r.http.PrepareReload)
	config.RegisterReloadHook(configureWorkers)
	config.RegisterReloadHook(configureHistory)
	config.RegisterReloadHook(logger.Reload)
	config.RegisterPrepareHook(uplink.PrepareReload)
	config.RegisterReloadHook(cron.Reload)
	config.Watch(func(err error) {
		if err != nil {
			logger.L.Warn("New configuration was not successfully read", zap.Error(err))
			return
		}
		logger.L.Info("New configuration read successfully")
		logReadiness()
	})
	r.cleanup = append(r.cleanup, config.Cleanup)
	return r, nil
}

// Stop joins the service owners in reverse startup order. Repeated calls are
// safe.
func (r *serverRuntime) Stop() {
	r.stop.Do(func() {
		for i := len(r.cleanup) - 1; i >= 0; i-- {
			r.cleanup[i]()
		}
	})
}

// Keep readiness markers for service supervisors tied to successful
// service activation, including when an existing socket was reused.
func logReadiness() {
	c := config.Get()
	if msg := c.KeyWarning(); msg != "" {
		logger.L.Warn(msg)
	}
	if c.Tier2 {
		for _, warning := range config.Tier2Warnings(c) {
			logger.L.Warn(warning)
		}
	}
	logger.L.Info("Accept thread ready.", zap.Int("listeners", len(c.Server.Listeners)))
	if c.Server.Status != (config.Endpoint{}) || len(c.Server.HTTPStatus)+len(c.Server.HTTPUpload) > 0 {
		logger.L.Info("HTTP thread ready.")
	}
}

func configureHistory() {
	historydb.Positions.SetRetention(time.Duration(config.Get().Server.LastPositionCache) * time.Second)
}

var defaultWorkers = runtime.GOMAXPROCS(0)

func configureWorkers() {
	workers := config.Get().Server.WorkerThreads
	if workers == 0 {
		workers = defaultWorkers
	}
	if workers != runtime.GOMAXPROCS(0) {
		runtime.GOMAXPROCS(workers)
	}
}
