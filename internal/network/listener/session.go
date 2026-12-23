package listener

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/meta"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
	"go.uber.org/zap"
)

// Zero config values use these defaults. A long input-idle timeout permits
// infrequent station transmissions; TCP keepalive detects broken connections.
const (
	defaultLoginTimeout  = 30 * time.Second
	defaultClientTimeout = 48 * time.Hour
)

// Retention windows for the per-client message-routing state.
const (
	// Retain RF sources observed in this IGate's input for message routing.
	heardRetention = 3 * time.Hour
	// A queued message permits one later position from its originator.
	courtesyRetention = 30 * time.Minute
)

// loginTimeoutDur returns the configured login timeout, or the default.
func loginTimeoutDur() time.Duration {
	if s := config.SessionLimits().LoginTimeout; s > 0 {
		return time.Duration(s) * time.Second
	}
	return defaultLoginTimeout
}

// clientTimeoutDur returns the configured client idle timeout, or the default.
func clientTimeoutDur() time.Duration {
	if s := config.SessionLimits().ClientTimeout; s > 0 {
		return time.Duration(s) * time.Second
	}
	return defaultClientTimeout
}

// clientSession owns one accepted connection and its routing/output state.
type clientSession struct {
	handoff      atomic.Pointer[sessionPause]
	warnings     dataplane.ClockWarnings
	conn         net.Conn
	mu           sync.Mutex // protects connection, identity, filter, position and UDP binding
	subscription *dataplane.Subscription

	probes        is2.Probes
	binary        atomic.Bool
	sequence      uint32 // protected by sendMu
	verification  pb.VerificationStatus
	metadata      *pb.ISPacket // owned by the input loop
	remote        netip.Addr
	callSign      string
	verified      bool
	loggedIn      bool
	quirks        bool
	directiveMode bool
	uptime        time.Time
	lastActive    time.Time
	software      string
	version       string
	mode          client.Mode
	filter        string
	// Published only after successful compilation at login or #filter update.
	compiledFilter  *filter.Filter
	position        filter.Position
	positionKnown   bool
	serverMessageID uint32 // next local reply ID, protected by mu

	server         *tcpServer
	listenerConfig *listenerPort // immutable settings captured at accept
	inputBuffer    int
	origin         dataplane.Origin
	udpFeed        *udpServer
	udpDestination netip.AddrPort

	// heard records sources uploaded through this IGate, not packets sent to it.
	heard *historydb.HeardList

	// courtesy reserves one position per correspondent in accepted queue order.
	// A write failure closes the session and discards all later reservations.
	courtesy *historydb.HeardList

	// dupefeed receives only duplicate packets with a diagnostic prefix.
	dupefeed bool

	// sendMu serialises queue admission with channel closure. It is independent
	// of mu because protocol handlers can enqueue while holding the state lock.
	sendMu       sync.Mutex
	sendCh       chan *outputLine
	outputBudget int64
	outputStop   chan struct{}
	outQBytes    atomic.Int64
	closed       atomic.Bool
	wg           sync.WaitGroup

	stats *metrics.Counters

	// Unix nanoseconds of the latest write transferring bytes (0 = none).
	lastTX atomic.Int64

	// msgRcpts counts complete writes of messages routed to the login/heard set.
	msgRcpts    atomic.Int64
	closeReason atomic.Pointer[string]

	heartbeatStopChan chan struct{}
	heartbeatMutex    sync.Mutex
}

// outQCap is the per-client output queue capacity (number of pending lines).
const outQCap = 1024

// Close stops admission and interrupts I/O. handleClient joins the workers.
func (c *clientSession) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.sendMu.Lock()
	c.stopOutputLocked()
	c.sendMu.Unlock()
	if c.udpFeed != nil {
		c.udpFeed.detach(c)
		c.udpFeed = nil
		c.udpDestination = netip.AddrPort{}
	}
	c.stopHeartbeat()
	releaseLogin(c)
	dataplane.Logins.Remove(c.origin.Session)

	if c.subscription != nil {
		c.subscription.Stop()
	}
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

// handleClient owns the accepted socket and the session's worker lifetime.
func (s *tcpServer) handleClient(conn net.Conn, settings *listenerPort) {
	defer s.wg.Done()
	defer conn.Close()
	remote := conn.RemoteAddr().String()
	if settings != nil && !settings.acl.Allow(remote) {
		logger.L.Info("Connection rejected by ACL", zap.String("remoteAddr", remote))
		return
	}
	c := s.newSession(conn, settings)
	readConn := c.conn
	if err := s.register(c); err != nil {
		if errors.Is(err, net.ErrClosed) {
			return
		}
		logger.L.Info("Connection rejected", zap.String("remote", remote), zap.Error(err))
		// Do not start a TLS handshake on an unregistered socket. There is
		// no input worker or read deadline to interrupt a silent peer
		if settings != nil && (settings.tlsConfig != nil || settings.is2) {
			return
		}
		response := "# Server full\r\n"
		if errors.Is(err, errPortFull) {
			response = "# Port full\r\n"
		}
		if readConn.SetWriteDeadline(time.Now().Add(time.Second)) == nil {
			_, _ = readConn.Write([]byte(response))
		}
		return
	}
	defer func() {
		c.Close()
		c.wg.Wait()
		s.unregister(c)
		logger.L.Info(fmt.Sprintf("Client (%s) closed", c.callSign), zap.String("remoteAddr", remote),
			zap.String("callsign", c.callSign), zap.String("reason", c.disconnectReason()))
	}()
	logger.L.Info("Client connected", zap.String("remoteAddr", remote))
	c.startWriter()
	c.startHeartbeat()
	if settings != nil && settings.is2 {
		if err := c.startIS2(false); err != nil {
			return
		}
	} else {
		name := meta.ServerText
		if settings != nil && settings.banner != "" {
			name = settings.banner
		}
		_ = c.Send("# " + name)
	}
	if !c.closed.Load() {
		c.readLoop(readConn)
	}
}

// newSession resolves the immutable accept-time settings. It does not start
// workers, reserve a client slot or take ownership of closing conn.
func (s *tcpServer) newSession(conn net.Conn, settings *listenerPort) *clientSession {
	ibuf, obuf := 0, 0
	mode, dupefeed := s.mode, false
	var tlsConfig *tls.Config
	if settings != nil {
		if settings.ibufBytes > 0 {
			ibuf = settings.ibufBytes
		}
		if settings.obufBytes > 0 {
			obuf = settings.obufBytes
		}
		mode, dupefeed, tlsConfig = settings.mode, settings.dupefeed, settings.tlsConfig
	}
	if ibuf <= 0 {
		ibuf = 1024
	}
	if tlsConfig != nil {
		conn = tls.Server(conn, tlsConfig)
	}
	applyKeepAlive(conn)
	now := time.Now()
	remote, _ := netip.ParseAddrPort(conn.RemoteAddr().String())
	return &clientSession{
		remote:        remote.Addr(),
		directiveMode: settings != nil && settings.directiveMode, quirks: settings != nil && settings.quirks,
		conn: conn, uptime: now, lastActive: now, mode: mode, dupefeed: dupefeed,
		server: s, listenerConfig: settings, inputBuffer: ibuf, origin: dataplane.ClientOrigin(""),
		heard: historydb.NewHeardListTTL(heardRetention), courtesy: historydb.NewHeardListTTL(courtesyRetention),
		outputBudget: int64(obuf), stats: new(metrics.Counters),
	}
}

func (c *clientSession) startDelivery() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.startDeliveryLocked()
}

// Subscribe under the login lock, after logresp is queued and before a
// writer can deliver it. Unauthenticated sockets do not consume the feed
func (c *clientSession) startDeliveryLocked() bool {
	if c.closed.Load() {
		return false
	}
	if c.subscription != nil {
		return true
	}
	feed := dataplane.UniquePackets
	if c.dupefeed {
		feed = dataplane.DuplicatePackets
	}
	c.subscription = dataplane.Default.SubscribeWithOptions(dataplane.SubscriptionOptions{
		Name: fmt.Sprintf("client/%d", c.origin.Session), Policy: dataplane.Disconnect,
		Feed: feed, ExcludeSession: c.origin.Session,
	})
	c.wg.Add(1)
	go c.runDelivery()
	return true
}

// lastActiveTime returns the client's last-active time under lock.
func (c *clientSession) lastActiveTime() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastActive
}

// isNonAPRSProbe recognises common HTTP/TLS probes on a plaintext APRS port.
func isNonAPRSProbe(raw string) bool {
	if raw == "" {
		return false
	}
	// TLS ClientHello starts with 0x16 (handshake) 0x03 (SSL/TLS major).
	if raw[0] == 0x16 {
		return true
	}
	// Reject control/binary leading bytes that valid APRS-IS lines never use.
	if raw[0] < 0x20 && raw[0] != '\r' && raw[0] != '\n' && raw[0] != '\t' {
		return true
	}
	// HTTP request lines.
	for _, m := range []string{"GET ", "POST ", "HEAD ", "PUT ", "DELETE ", "OPTIONS ", "CONNECT ", "TRACE "} {
		if strings.HasPrefix(raw, m) {
			return true
		}
	}
	return strings.Contains(raw, "HTTP/")
}
