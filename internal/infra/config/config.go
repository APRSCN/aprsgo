package config

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/signal"
	"slices"
	"sync"
	"sync/atomic"
)

var source Source
var config StaticConfig
var configRWMutex sync.RWMutex
var debug atomic.Bool
var reloadMu sync.Mutex

// Debug reports whether the active configuration came from config_debug.yaml.
func Debug() bool { return debug.Load() }

// PrepareHook reserves resources for a candidate. On success it returns two
// non-nil actions: commit cannot fail, rollback releases the reservations.
// Neither action may start another configuration reload.
type PrepareHook func(StaticConfig) (commit, rollback func(), err error)

var (
	reloadHooksMu  sync.Mutex
	prepareHooks   []PrepareHook
	reloadHooks    []func()
	signalMu       sync.Mutex
	signalStopChan chan struct{}
	signalDone     chan struct{}
)

// RegisterPrepareHook registers a resource owner for transactional reloads.
func RegisterPrepareHook(fn PrepareHook) {
	reloadHooksMu.Lock()
	defer reloadHooksMu.Unlock()
	prepareHooks = append(prepareHooks, fn)
}

// RegisterReloadHook registers a notification after configuration publication.
// Resource acquisition that can fail belongs in a PrepareHook.
func RegisterReloadHook(fn func()) {
	reloadHooksMu.Lock()
	defer reloadHooksMu.Unlock()
	reloadHooks = append(reloadHooks, fn)
}

// apply prepares every participant before publishing any configuration. The
// reload mutex also prevents two preparations from reserving the same sockets.
func apply(candidate StaticConfig, isDebug bool) error {
	reloadMu.Lock()
	defer reloadMu.Unlock()
	return applyLocked(candidate, isDebug)
}

func applyLocked(candidate StaticConfig, isDebug bool) error {
	reloadHooksMu.Lock()
	prepares := slices.Clone(prepareHooks)
	notifications := slices.Clone(reloadHooks)
	reloadHooksMu.Unlock()
	var commits, rollbacks []func()
	for _, prepare := range prepares {
		commit, rollback, err := prepare(clone(candidate))
		if err != nil {
			for i := len(rollbacks) - 1; i >= 0; i-- {
				rollbacks[i]()
			}
			return err
		}
		commits, rollbacks = append(commits, commit), append(rollbacks, rollback)
	}
	Set(candidate)
	debug.Store(isDebug)
	for _, commit := range commits {
		commit()
	}
	for _, notify := range notifications {
		notify()
	}
	return nil
}

// ErrRestartRequired reports a valid change that cannot be applied to live sessions
var ErrRestartRequired = errors.New("process restart required")

// Reload loads a fresh candidate. Parse or preparation errors keep the current
// configuration and services active.
func Reload() error {
	reloadMu.Lock()
	defer reloadMu.Unlock()
	candidate, isDebug, err := source.Read()
	if err != nil {
		return err
	}
	previous := Get()
	if candidate.Log != previous.Log || candidate.Server.RunDir != previous.Server.RunDir || candidate.Server.FileLimit != previous.Server.FileLimit {
		return fmt.Errorf("%w: run directory, file limit or log output changed", ErrRestartRequired)
	}
	if (previous.DirectiveMode || previous.Tier2) && candidate.Server.ID != previous.Server.ID {
		return fmt.Errorf("%w: server ID changed", ErrRestartRequired)
	}
	return applyLocked(candidate, isDebug)
}

// Init loads the selected source and retains its overrides for future reloads.
func Init(src Source) error {
	reloadMu.Lock()
	defer reloadMu.Unlock()
	candidate, isDebug, err := src.Read()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	source = src
	Set(candidate)
	debug.Store(isDebug)
	return nil
}

// Watch starts reload signal handling. Optional observers receive the result
// after the reload lock has been released and must return before stop.
func Watch(observers ...func(error)) {
	signalMu.Lock()
	defer signalMu.Unlock()
	if signalStopChan != nil {
		return
	}
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, reloadSignals...)
	stop, done := make(chan struct{}), make(chan struct{})
	signalStopChan, signalDone = stop, done
	go func() {
		defer close(done)
		defer signal.Stop(sigChan)
		for {
			select {
			case <-sigChan:
				err := Reload()
				for _, observer := range observers {
					observer(err)
				}
				if err != nil && len(observers) == 0 {
					log.Println("reload config failed:", err)
				}
			case <-stop:
				return
			}
		}
	}()
}

// Cleanup joins signal handling and releases the hooks of the stopped
// runtime. A later start must not reload its predecessor's HTTP server
func Cleanup() {
	signalMu.Lock()
	defer signalMu.Unlock()
	if signalStopChan != nil {
		close(signalStopChan)
		<-signalDone
		signalStopChan, signalDone = nil, nil
		reloadMu.Lock()
		reloadHooksMu.Lock()
		prepareHooks, reloadHooks = nil, nil
		reloadHooksMu.Unlock()
		reloadMu.Unlock()
	}
}

// Get returns an independent snapshot, including all nested slices.
func Get() StaticConfig {
	configRWMutex.RLock()
	defer configRWMutex.RUnlock()
	return clone(config)
}

// Set installs a programmatic configuration without executing reload hooks.
// File-backed startup and reconfiguration use Init and Reload.
func Set(c StaticConfig) {
	configRWMutex.Lock()
	defer configRWMutex.Unlock()
	config = clone(c)
}

func clone(c StaticConfig) StaticConfig {
	c.Server.PeerKeys = maps.Clone(c.Server.PeerKeys)
	c.Server.HTTPStatus = slices.Clone(c.Server.HTTPStatus)
	c.Server.HTTPUpload = slices.Clone(c.Server.HTTPUpload)
	c.Server.DisallowIGateCall = slices.Clone(c.Server.DisallowIGateCall)
	c.Server.DisallowLoginCall = slices.Clone(c.Server.DisallowLoginCall)
	c.Server.DisallowSourceCall = slices.Clone(c.Server.DisallowSourceCall)
	c.Server.Listeners = slices.Clone(c.Server.Listeners)
	for i := range c.Server.Listeners {
		c.Server.Listeners[i].ACL = slices.Clone(c.Server.Listeners[i].ACL)
	}
	c.Server.Uplinks = slices.Clone(c.Server.Uplinks)
	c.Server.Peer.Peers = slices.Clone(c.Server.Peer.Peers)
	c.Server.PeerGroups = slices.Clone(c.Server.PeerGroups)
	for i := range c.Server.PeerGroups {
		c.Server.PeerGroups[i].Peers = slices.Clone(c.Server.PeerGroups[i].Peers)
	}
	return c
}

// FreezeReload holds configuration and resource changes steady during handoff.
// The caller must release before Cleanup waits for a queued SIGHUP reload.
func FreezeReload() func() {
	reloadMu.Lock()
	return reloadMu.Unlock
}
