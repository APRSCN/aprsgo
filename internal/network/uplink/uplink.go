package uplink

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/meta"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

// active holds the currently-connected uplink client per group (a group has at
// most one active link; multiple groups give parallel uplinks). It is read by
// the status handler and the per-group managers, so all access goes through the
// accessors below.
var (
	active   = make(map[string]*client.Client)
	clientMu sync.RWMutex
)

// uplink manager state. stopCh signals all manager/stats goroutines to exit;
// it is replaced (re-armed) by Init/Reload and read by the goroutines and Stop,
// so every access goes through stopMu.
var (
	stopMu         sync.Mutex
	stopCh         <-chan struct{}
	managerContext context.Context
	managerCancel  context.CancelFunc
	lifecycleMu    sync.Mutex
	installed      *feedPlan
	mgrWG          sync.WaitGroup
)

// currentStop returns the active stop channel under the lock. Goroutines call
// this once at startup so a concurrent re-arm (Init/Reload) cannot race the
// read of the package variable.
func currentStop() <-chan struct{} {
	stopMu.Lock()
	defer stopMu.Unlock()
	return stopCh
}

func currentContext() context.Context {
	stopMu.Lock()
	defer stopMu.Unlock()
	return managerContext
}

func armStop() {
	stopMu.Lock()
	defer stopMu.Unlock()
	managerContext, managerCancel = context.WithCancel(context.Background())
	stopCh = managerContext.Done()
}

func closeStop() {
	stopMu.Lock()
	defer stopMu.Unlock()
	if managerCancel != nil {
		managerCancel()
	}
}

// reconnect backoff bounds.
const (
	minBackoff = 1 * time.Second
	maxBackoff = 30 * time.Second
)

// TCP keepalive parameters for uplink connections: probe after this idle time,
// at this interval, dropping the link after this many failed probes.
const (
	uplinkKeepAliveIdle     = 10 * time.Minute
	uplinkKeepAliveInterval = 20 * time.Second
	uplinkKeepAliveCount    = 3
)

// uplinkTarget is one configured uplink endpoint within a group.
type uplinkTarget struct {
	mode      string
	protocol  string
	host      string
	port      int
	cfg       *config.StaticConfig
	transport []client.Option
	is2       bool
	secure    bool
	inherited *inheritedFeed
}

// activeClients returns a snapshot of all currently-active uplink clients keyed by
// group name.
func activeClients() map[string]*client.Client {
	clientMu.RLock()
	defer clientMu.RUnlock()
	out := make(map[string]*client.Client, len(active))
	for g, c := range active {
		if c != nil {
			out[g] = c
		}
	}
	return out
}

// setClient publishes (or clears, when c is nil) the active client for a group.
func setClient(group string, c *client.Client) {
	clientMu.Lock()
	if c == nil {
		delete(active, group)
	} else {
		active[group] = c
	}
	clientMu.Unlock()
}

// groupedUplinks partitions the configured uplinks by group name (empty group
// name maps to the "default" group), preserving order within each group.
func groupedUplinks(cfg config.StaticConfig) (map[string][]uplinkTarget, error) {
	groups := make(map[string][]uplinkTarget)
	for i, up := range cfg.Server.Uplinks {
		transport, err := prepareTransport(up, cfg)
		if err != nil {
			return nil, fmt.Errorf("uplink %q: %w", up.Name, err)
		}
		g := up.GroupName()
		if up.Mode == "multiro" {
			g = fmt.Sprintf("multiro/%d/%s", i+1, up.Name)
			up.Mode = "ro"
		}
		groups[g] = append(groups[g], uplinkTarget{
			mode: up.Mode, protocol: up.Protocol, host: up.Host, port: up.Port,
			cfg: &cfg, transport: transport, is2: up.IS2, secure: up.TLS,
		})
	}
	return groups, nil
}

// Init starts configured uplink groups and the shared traffic samplers.
func Init() error {
	return StartWithFeed(nil)
}

// CheckConfig verifies transport material without contacting an upstream.
func CheckConfig(cfg config.StaticConfig) error {
	_, err := groupedUplinks(cfg)
	return err
}

// Keep the settings that determine the connection separate from mutable
// client admission limits, monitoring intervals and downstream policies.
type feedPlan struct {
	identity, passcode, ipv4, ipv6 string
	buffer, timeout, workers       int
	directiveMode, tier2           bool
	links                          []config.UplinkConfig
}

func plan(c config.StaticConfig) *feedPlan {
	s := &c.Server
	return &feedPlan{identity: s.ID, passcode: s.Passcode, ipv4: s.UplinkBindV4, ipv6: s.UplinkBindV6,
		buffer: s.BuffSize, timeout: s.UpstreamTimeout, workers: s.WorkerThreads, directiveMode: c.DirectiveMode, tier2: c.Tier2, links: slices.Clone(s.Uplinks)}
}

func (p *feedPlan) reusable(next *feedPlan) bool {
	if p == nil || len(p.links) == 0 || !slices.Equal(p.links, next.links) {
		return false
	}
	for _, u := range p.links {
		// Reloading the same TLS paths may rotate credentials or revoke a
		// certificate. Always rebuild these links after fresh validation.
		if u.TLS {
			return false
		}
	}
	return p.identity == next.identity && p.passcode == next.passcode && p.ipv4 == next.ipv4 && p.ipv6 == next.ipv6 &&
		p.buffer == next.buffer && p.timeout == next.timeout && p.workers == next.workers && p.directiveMode == next.directiveMode && p.tier2 == next.tier2
}

// PrepareReload loads trust stores and certificates before replacing any link.
// Unrelated changes preserve an existing non-TLS feed and its retry state.
func PrepareReload(cfg config.StaticConfig) (commit, rollback func(), err error) {
	targets, err := groupedUplinks(cfg)
	if err != nil {
		return nil, nil, err
	}
	return func() { activate(cfg, targets, nil) }, func() {}, nil
}

func activate(cfg config.StaticConfig, targets map[string][]uplinkTarget, feed *upgrade.Feed) {
	next := plan(cfg)
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	if installed.reusable(next) {
		return
	}
	// Duplicate the descriptor and allocate a relay queue only when there
	// will be a new manager to own them
	if feed != nil {
		if err := inheritFeed(cfg, targets, feed); err != nil {
			logger.L.Warn("Cannot adopt regional feed, reconnecting", zap.Error(err))
		}
	}
	stopLocked()
	installed = next

	armStop()
	startManagers(targets)

	// Start stats
	mgrWG.Add(2)
	go rate()
	go stats()

	logger.L.Debug("Uplink daemon initialised")
}

// startManagers launches one owner per group. Each owner has one live session.
func startManagers(prepared map[string][]uplinkTarget) {
	ctx := currentContext()
	groupsMu.Lock()
	groups = make(map[string]*groupStatus)
	groupsMu.Unlock()
	for name, targets := range prepared {
		mgrWG.Add(1)
		go manageGroup(ctx, name, targets)
	}
}

func manageGroup(ctx context.Context, group string, targets []uplinkTarget) {
	defer mgrWG.Done()
	g := registerGroup(group)
	defer g.setState("stopped", nil)
	defer logger.L.Info("Uplink thread has terminated.", zap.String("group", group))
	first := 0
	for i := range targets {
		if targets[i].inherited != nil {
			// A backup may be the active route at the instant of exec
			first = i
			defer func() {
				if f := targets[i].inherited; f != nil {
					f.close()
				}
			}()
			break
		}
	}
	if err := upgrade.WaitActive(ctx); err != nil {
		return
	}
	if len(targets) == 0 {
		<-ctx.Done()
		return
	}
	logger.L.Debug(fmt.Sprintf("Uplink: %d uplinks configured, 0 are connected, need to pick new", len(targets)), zap.String("group", group))
	backoff := minBackoff
	for index := first; ctx.Err() == nil; index = (index + 1) % len(targets) {
		up := targets[index]
		targets[index].inherited = nil
		connected := tryUplink(ctx, g, up)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = minBackoff
		}
		if index == len(targets)-1 {
			g.setState("backoff", nil)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

// tryUplink connects to a single uplink and, on success, blocks until the link
// drops. It returns true if a connection was established (regardless of how it
// later ended), false if the initial connect failed.
func tryUplink(ctx context.Context, g *groupStatus, up uplinkTarget) bool {
	group := g.name
	saved := up.inherited
	up.inherited = nil
	var lastRX time.Time
	if saved != nil {
		defer saved.close()
		lastRX = saved.LastRX
	}
	g.mu.Lock()
	g.target, g.state, g.lastRX = up, "connecting", lastRX
	g.mu.Unlock()
	if (up.protocol != "tcp" && up.protocol != "sctp") || (up.mode != "full" && up.mode != "fullfeed" && up.mode != "ro") {
		logger.L.Error("Unsupported uplink mode or transport", zap.String("group", group), zap.String("mode", up.mode), zap.String("protocol", up.protocol))
		return false
	}
	c, binary := up.clientFor(g)
	defer c.Close()
	var err error
	if saved == nil {
		err = c.ConnectContext(ctx)
	} else {
		if binary != nil {
			binary.seq = saved.Sequence
		}
		err = c.AdoptStream(ctx, saved.Stream)
	}
	if err != nil {
		g.setState("disconnected", err)
		logger.L.Debug("Uplink connect failed", zap.String("group", group),
			zap.String("host", up.host), zap.Int("port", up.port), zap.Error(err))
		return false
	}
	up.runConnected(g, c, binary, saved)
	return true
}

// A single group owner runs until the socket and relay workers have stopped
func (up uplinkTarget) runConnected(g *groupStatus, c *client.Client, binary *binaryUplink, saved *inheritedFeed) {
	group := g.name
	unregister := registerUpstream(c)
	defer unregister()

	// Reserve the relay subscription before advertising an active, writable
	// route. A readiness probe observing "up" can now submit immediately.
	var sub *dataplane.Subscription
	if saved != nil {
		sub = saved.queue
	} else if c.Mode() != client.ReadOnly {
		sub = subscribeFeed(group)
	}
	g.mu.Lock()
	g.client, g.state, g.binary, g.lastError, g.queue = c, "up", binary, "", sub
	g.unavailableSince = time.Time{}
	g.mu.Unlock()

	var pumpDone, watchDone chan struct{}
	if sub != nil {
		pumpDone, watchDone = make(chan struct{}), make(chan struct{})
		go func() { defer close(pumpDone); sendHandler(c, sub.Items(), g) }()
		go func() { defer close(watchDone); g.watchQueue(c, sub) }()
	}
	setClient(group, c)
	if binary != nil {
		if err := binary.Ping(); err != nil {
			c.Close()
		}
	}
	message := "Uplink logged in to server "
	if saved != nil {
		message = "Resumed established uplink to server "
	}
	logger.L.Info(message+c.ServerID(), zap.String("group", group),
		zap.String("host", up.host), zap.Int("port", up.port), zap.String("mode", up.mode))
	c.Wait()
	if sub != nil {
		sub.Stop()
		<-pumpDone
		<-watchDone
		q := sub.Stats()
		g.mu.Lock()
		g.queueDropped += q.Dropped
		g.queueAbandoned += q.Abandoned
		g.queue = nil
		g.mu.Unlock()
	}
	g.mu.Lock()
	g.client, g.state, g.binary = nil, "disconnected", nil
	g.unavailableSince = time.Now()
	if (sub == nil || sub.Err() == nil) && c.LastError() != nil {
		g.lastError = c.LastError().Error()
	}
	g.mu.Unlock()
	setClient(group, nil)
	logger.L.Info("Uplink disconnected", zap.String("group", group),
		zap.String("host", up.host), zap.Int("port", up.port))
}

// Install both the server name and its Q trace address for the lifetime
// of the link. Every successful registration has one matching removal.
func registerUpstream(c *client.Client) func() {
	session := dataplane.ClientOrigin(c.ServerID())
	dataplane.Logins.Add(session.Session, c.ServerID())
	host, _, _ := net.SplitHostPort(c.RemoteAddr())
	ip := net.ParseIP(host)
	if ip == nil {
		return func() { dataplane.Logins.Remove(session.Session) }
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	address := dataplane.ClientOrigin("")
	dataplane.Logins.Add(address.Session, fmt.Sprintf("%X", []byte(ip)))
	return func() {
		dataplane.Logins.Remove(address.Session)
		dataplane.Logins.Remove(session.Session)
	}
}

func (up uplinkTarget) clientFor(g *groupStatus) (*client.Client, *binaryUplink) {
	cfg := up.cfg
	if cfg == nil {
		fallback := config.Get()
		cfg = &fallback
	}
	var c *client.Client
	opts := []client.Option{
		client.WithServerIDCheck(func(_ net.Conn, id string) error {
			if cfg.Tier2 && !aprsutils.ValidateLoginCallsign(id) {
				return fmt.Errorf("%w: invalid regional hub ID", client.ErrLogin)
			}
			if strings.EqualFold(id, cfg.Server.ID) {
				return fmt.Errorf("%w: upstream uses our server ID", client.ErrLogin)
			}
			return nil
		}),
		client.WithTrafficHandler(func(sent, received int) {
			counters.AddSentBytes(uint64(sent))
			counters.AddReceivedBytes(uint64(received))
			g.counters.AddSentBytes(uint64(sent))
			g.counters.AddReceivedBytes(uint64(received))
		}),
		client.WithBufSize(cfg.Server.BuffSize * 1024),
		client.WithLogger(&ZapLogger{logger: logger.L}),
		client.WithSoftwareAndVersion(
			meta.ENName, meta.Codename+"/"+meta.Version,
		),
		client.WithHandler(func(packet string) {
			remoteIP, _, _ := net.SplitHostPort(c.RemoteAddr())
			recvGroupPacket(g, packet, c.ServerID(), remoteIP)
		}),
		// Group manager owns reconnection; the library owns one session.
		client.WithRetryTimes(0),
		client.WithRequireVerified(true),
		client.WithWriteTimeout(5 * time.Second),
		client.WithInvalidPacketHandler(func(error) {
			counters.AddReceivedErrors(1)
			g.counters.AddReceivedErrors(1)
		}),
		// Detect a dead but idle upstream via TCP keepalive.
		client.WithKeepAlive(uplinkKeepAliveIdle, uplinkKeepAliveInterval, uplinkKeepAliveCount),
	}
	// Apply the configured upstream idle timeout, if any.
	if t := cfg.Server.UpstreamTimeout; t > 0 {
		opts = append(opts, client.WithReadTimeout(time.Duration(t)*time.Second))
	}
	// Bind a local source address if configured.
	if v4, v6 := cfg.Server.UplinkBindV4, cfg.Server.UplinkBindV6; v4 != "" || v6 != "" {
		opts = append(opts, client.WithLocalAddr(v4, v6))
	}

	opts = append(opts, up.transport...)
	var binary *binaryUplink
	if up.is2 {
		binary = &binaryUplink{group: g, call: cfg.Server.ID, pass: cfg.Server.Passcode}
		opts = append(opts, client.WithStreamFraming(binary))
	}
	mode := client.Fullfeed
	if up.mode == "ro" {
		mode = client.ReadOnly
	}
	c = client.NewClient(
		cfg.Server.ID,
		cfg.Server.Passcode,
		mode, client.TCP,
		up.host, up.port,
		opts...,
	)

	if binary != nil {
		binary.c = c
	}
	return c, binary
}

// Reload applies the current uplink settings, retaining unchanged plain feeds.
func Reload() {
	if err := Init(); err != nil {
		logger.L.Error("Uplink reload failed", zap.Error(err))
	}
}

// Stop terminates the uplink managers and closes every active client.
func Stop() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	stopLocked()
}

func stopLocked() {
	installed = nil
	closeStop()
	for _, c := range activeClients() {
		c.Close()
	}
	mgrWG.Wait()
}
