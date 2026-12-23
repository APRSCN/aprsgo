package listener

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/pkg/acl"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
	"go.uber.org/zap"
)

var errTLSMaterial = errors.New("load listener TLS credentials")

var managerMu sync.Mutex
var updateStop chan struct{}
var updateDone chan struct{}

func address(host string, port int) string {
	host = strings.Trim(host, "[]")
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (l *listenerPort) key() string { return l.Protocol + ":" + address(l.Host, l.Port) }

func buildListener(lc config.ListenerConfig, globalBuf int) (*listenerPort, error) {
	if lc.Mode == "igate" || lc.Mode == "userfilter" {
		lc.Mode = "client"
	}
	switch lc.Mode {
	case "fullfeed", "client", "clientonly", "dupefeed", "udpsubmit":
	default:
		return nil, fmt.Errorf("unsupported mode %q", lc.Mode)
	}
	if lc.Port < 0 || lc.Port > 65535 || lc.MaxClients < 0 || lc.IBufSize < 0 || lc.OBufSize < 0 {
		return nil, fmt.Errorf("invalid port, client limit or buffer size")
	}
	lf, err := filter.CompileChecked(lc.Filter)
	if err != nil {
		return nil, fmt.Errorf("filter: %w", err)
	}
	al, err := acl.Compile(lc.ACL)
	if err != nil {
		return nil, fmt.Errorf("ACL: %w", err)
	}
	if globalBuf <= 0 {
		globalBuf = 128
	}
	ibuf, obuf := globalBuf, globalBuf
	if lc.IBufSize > 0 {
		ibuf = lc.IBufSize
	}
	if lc.OBufSize > 0 {
		obuf = lc.OBufSize
	}
	l := &listenerPort{
		is2: lc.IS2, upgrade: !lc.NoIS2Upgrade && !lc.IS2 && lc.Protocol != "udp",
		Name: lc.Name, Type: lc.Mode, Protocol: lc.Protocol, Host: lc.Host, Port: lc.Port,
		Visible: lc.Visible, Filter: lc.Filter, compiledFilter: lf, acl: al,
		maxClients: lc.MaxClients, ibufBytes: ibuf * 1024, obufBytes: obuf * 1024,
		dupefeed: lc.Mode == "dupefeed", mode: client.Mode(lc.Mode),
	}
	if lc.Mode == "client" || lc.Mode == "clientonly" {
		l.mode = client.IGate
	}
	if l.dupefeed {
		l.mode = client.Fullfeed
		if l.Visible == "" {
			l.Visible = "hidden"
		}
	}
	if lc.Mode == "udpsubmit" && lc.Protocol != "udp" {
		return nil, fmt.Errorf("udpsubmit requires UDP")
	}
	if lc.TLS && lc.Protocol != "tcp" {
		return nil, fmt.Errorf("TLS requires TCP")
	}
	if !lc.TLS && (lc.Cert != "" || lc.Key != "" || lc.ClientCA != "") {
		return nil, fmt.Errorf("certificate settings require TLS")
	}
	switch lc.Protocol {
	case "tcp", "sctp":
		l.tcpServer = newTCPServer(l.mode, l)
		if lc.Protocol == "sctp" {
			if err := l.tcpServer.SetSCTP(); err != nil {
				return nil, err
			}
		}
		if lc.TLS {
			if err := l.loadTLS(lc); err != nil {
				return l, fmt.Errorf("%w: %w", errTLSMaterial, err)
			}
		}
	case "udp":
		l.udpServer = newUDPServer(l)
	default:
		return nil, fmt.Errorf("unsupported transport %q", lc.Protocol)
	}
	return l, nil
}

// PrepareReload validates settings and binds new addresses without accepting.
// The caller must invoke exactly one of commit/rollback. Same-address sockets
// are retained; existing TCP sessions keep their settings until reconnecting.
func PrepareReload(cfg config.StaticConfig) (commit, rollback func(), err error) {
	managerMu.Lock()
	old := snapshotListeners()
	byAddress := make(map[string]*listenerPort, len(old))
	for _, l := range old {
		byAddress[l.key()] = l
	}
	var built, added []*listenerPort
	var warnings []func()
	rollback = func() {
		for _, l := range added {
			l.stop()
		}
		managerMu.Unlock()
	}
	fail := func(err error) (func(), func(), error) { rollback(); return nil, nil, err }
	seen := make(map[string]bool)
	for _, lc := range cfg.Server.Listeners {
		l, err := buildListener(lc, cfg.Server.BuffSize)
		if err != nil {
			if !cfg.DirectiveMode || len(old) == 0 || !errors.Is(err, errTLSMaterial) {
				return fail(fmt.Errorf("listener %q: %w", lc.Name, err))
			}
			// A failed rotation may retain the previous complete TLS context.
			// Never leave a plaintext port open after a failed switch to TLS.
			prev := byAddress[l.key()]
			if prev == nil || prev.tlsConfig == nil || (lc.RequireClientCert && !prev.requireCert) || (lc.CRL != "" && !prev.hasCRL) {
				warnings = append(warnings, func() {
					logger.L.Error("Failed to open configured listeners, going on without them", zap.String("port", lc.Name), zap.Error(err))
				})
				continue
			}
			l.tlsConfig, l.authority = prev.tlsConfig, prev.authority
			l.requireCert, l.hasCRL = prev.requireCert, prev.hasCRL
			warnings = append(warnings, func() {
				logger.L.Warn("TLS reload failed, keeping the previous TLS key, certificates and revocation lists", zap.String("port", lc.Name), zap.Error(err))
			})
		}
		l.directiveMode, l.quirks = cfg.DirectiveMode, cfg.Server.QuirksMode
		l.noIS2 = cfg.NoIS2
		l.regionalFilter = cfg.Tier2 && lc.RegionalFilter()
		l.banner = cfg.Server.LoginBanner
		l.upgrade = l.upgrade && !l.quirks && l.banner == ""
		key := l.key()
		if seen[key] {
			return fail(fmt.Errorf("duplicate listener address %s", key))
		}
		seen[key] = true
		if existing := byAddress[key]; existing != nil {
			l.tcpServer, l.udpServer = existing.tcpServer, existing.udpServer
		} else {
			added = append(added, l)
			if l.tcpServer != nil {
				logger.L.Info(fmt.Sprintf("Binding listening %s socket: %s", strings.ToUpper(l.Protocol), address(l.Host, l.Port)))
				err = l.tcpServer.bind(address(l.Host, l.Port))
			} else {
				err = l.udpServer.bind(address(l.Host, l.Port))
			}
			if err != nil {
				return fail(fmt.Errorf("bind %s: %w", key, err))
			}
		}
		built = append(built, l)
	}
	commit = func() {
		defer managerMu.Unlock()
		for _, warn := range warnings {
			warn()
		}
		for _, l := range built {
			l.publishOwner()
		}
		portsMu.Lock()
		ports = built
		portsMu.Unlock()
		sampleClients()
		for _, l := range added {
			if l.tcpServer != nil {
				l.tcpServer.start()
			} else {
				l.udpServer.start()
			}
		}
		for _, l := range old {
			if !seen[l.key()] {
				logger.L.Info(fmt.Sprintf("(%s %s) no longer in configuration", l.Protocol, address(l.Host, l.Port)))
				l.stop()
			}
		}
	}
	return commit, rollback, nil
}

// Publish the new settings together with a snapshot of the retained socket
func (l *listenerPort) publishOwner() {
	if l.tcpServer != nil {
		s := l.tcpServer
		s.mu.Lock()
		defer s.mu.Unlock()
		if previous := s.owner.Load(); previous != nil {
			l.peakClient.Store(previous.peakClient.Load())
		}
		l.setOnlineClient(len(s.clients))
		l.SetStats(s.stats.Snapshot())
		s.owner.Store(l)
		return
	}
	l.udpServer.setOwner(l)
	if l.Type == "udpsubmit" {
		l.udpServer.closeFeeds()
	}
}

// Init binds the configured endpoints and starts one client status sampler.
func Init() error {
	if err := Reload(); err != nil {
		return err
	}
	managerMu.Lock()
	defer managerMu.Unlock()
	if updateStop == nil {
		updateStop, updateDone = make(chan struct{}), make(chan struct{})
		go func(stop, done chan struct{}) { defer close(done); sampleClientsLoop(stop) }(updateStop, updateDone)
	}
	return nil
}

// Reload applies the current configuration, retaining the old service on error.
func Reload() error {
	commit, _, err := PrepareReload(config.Get())
	if err != nil {
		return err
	}
	commit()
	logger.L.Info("ports reloaded")
	return nil
}

// Stop ends listener services and their status sampler. It is idempotent.
func Stop() {
	managerMu.Lock()
	defer managerMu.Unlock()
	if updateStop != nil {
		close(updateStop)
		<-updateDone
		updateStop, updateDone = nil, nil
	}
	for _, l := range snapshotListeners() {
		l.stop()
	}
	portsMu.Lock()
	ports = nil
	portsMu.Unlock()
	snapshotMu.Lock()
	clientSnapshots = nil
	snapshotMu.Unlock()
}

// CheckConfig loads certificates and compiles per-port settings without
// binding sockets, starting workers or modifying the active configuration.
func CheckConfig(cfg config.StaticConfig) error {
	for _, lc := range cfg.Server.Listeners {
		if _, err := buildListener(lc, cfg.Server.BuffSize); err != nil {
			return fmt.Errorf("listener %q: %w", lc.Name, err)
		}
	}
	return nil
}
