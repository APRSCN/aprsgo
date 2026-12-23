package uplink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/network/sctpstream"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/APRSCN/aprsutils/client"
)

// Store only the authenticated connection and route, never the passcode,
// private keys, client options or callbacks from the old executable
type savedFeed struct {
	Group    string             `json:"group"`
	Host     string             `json:"host"`
	Port     int                `json:"port"`
	Stream   client.StreamState `json:"stream"`
	SCTP     *sctpstream.State  `json:"sctp,omitempty"`
	Sequence uint32             `json:"sequence"`
	LastRX   time.Time          `json:"last_rx"`
}

// PausedFeed owns a temporary input pause, not the running group or socket.
type PausedFeed struct {
	state   savedFeed
	group   *groupStatus
	conn    *client.Client
	queue   *dataplane.Subscription
	binary  *binaryUplink
	release func()
}

// PauseRegional stops admission from the single regional hub before the
// subscriber queues drain. TLS and disconnected feeds reconnect normally.
// The caller holds the configuration freeze and must call Resume on return.
func PauseRegional(ctx context.Context, cfg config.StaticConfig) (*PausedFeed, error) {
	if !cfg.Tier2 || len(cfg.Server.Uplinks) == 0 {
		return nil, nil
	}
	name := cfg.Server.Uplinks[0].GroupName()
	groupsMu.RLock()
	g := groups[name]
	groupsMu.RUnlock()
	if g == nil {
		return nil, nil
	}
	g.mu.Lock()
	if g.state != "up" || g.client == nil || g.target.secure || g.queue == nil {
		g.mu.Unlock()
		return nil, nil
	}
	p := &PausedFeed{group: g, conn: g.client, queue: g.queue, binary: g.binary}
	p.state.Group, p.state.Host, p.state.Port = name, g.target.host, g.target.port
	g.mu.Unlock()

	stream, release, err := p.conn.PauseInput(ctx)
	if errors.Is(err, client.ErrClosed) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("pause regional feed: %w", err)
	}
	p.state.Stream, p.release = stream, release
	return p, nil
}

// Resume resumes the original reader after a failed exec. A nil feed is safe.
func (p *PausedFeed) Resume() {
	if p != nil {
		p.release()
	}
}

// Capture drains previously admitted outbound packets before copying the
// socket. Call while dispatch and all transferable readers are paused. The
// caller owns the returned file until exec or rollback.
func (p *PausedFeed) Capture(ctx context.Context) (*upgrade.Feed, error) {
	if p == nil {
		return nil, nil
	}
	drained := make(chan struct{})
	if err := p.queue.Barrier(ctx, func() { close(drained) }); err != nil {
		return nil, fmt.Errorf("drain hub queue: %w", err)
	}
	select {
	case <-drained:
	case <-p.queue.Done():
		return nil, client.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if !p.conn.Up() {
		return nil, client.ErrClosed
	}
	p.group.mu.Lock()
	p.state.LastRX = p.group.lastRX
	p.group.mu.Unlock()
	if p.binary != nil {
		p.binary.sendMu.Lock()
		p.state.Sequence = p.binary.seq
		p.binary.sendMu.Unlock()
	}
	conn := p.state.Stream.Conn
	if sc, ok := conn.(interface{ Snapshot() sctpstream.State }); ok {
		state := sc.Snapshot()
		p.state.SCTP = &state
	}
	socket, ok := conn.(syscall.Conn)
	if !ok {
		return nil, errors.New("regional feed cannot transfer its descriptor")
	}
	data, err := json.Marshal(p.state)
	if err != nil {
		return nil, err
	}
	f, err := upgrade.DuplicateSocket(socket)
	if err != nil {
		return nil, fmt.Errorf("duplicate regional feed: %w", err)
	}
	return &upgrade.Feed{File: f, State: data}, nil
}

type inheritedFeed struct {
	savedFeed
	queue *dataplane.Subscription
}

func (f *inheritedFeed) close() {
	f.queue.Stop()
	_ = f.Stream.Conn.Close()
}

func subscribeFeed(name string) *dataplane.Subscription {
	return dataplane.Default.SubscribeWithOptions(dataplane.SubscriptionOptions{
		Name: "uplink/" + name, Policy: dataplane.Disconnect, Feed: dataplane.RelayPackets,
	})
}

// StartWithFeed starts the configured groups, reusing a matching private
// regional feed when supplied. An incompatible socket falls back to a fresh
// connection. Transport configuration errors still abort startup.
func StartWithFeed(feed *upgrade.Feed) error {
	cfg := config.Get()
	targets, err := groupedUplinks(cfg)
	if err != nil {
		return err
	}
	activate(cfg, targets, feed)
	return nil
}

func inheritFeed(cfg config.StaticConfig, targets map[string][]uplinkTarget, feed *upgrade.Feed) error {
	var state savedFeed
	if err := json.Unmarshal(feed.State, &state); err != nil {
		return err
	}
	if !cfg.Tier2 || state.Stream.Call != cfg.Server.ID || len(targets) != 1 {
		return client.ErrHandoff
	}
	group := targets[state.Group]
	for i := range group {
		up := &group[i]
		if up.secure || up.host != state.Host || up.port != state.Port || up.is2 != state.Stream.Binary ||
			(up.protocol == "sctp") != (state.SCTP != nil) || up.mode == "ro" {
			continue
		}
		var conn net.Conn
		var err error
		if state.SCTP != nil {
			conn, err = sctpstream.FileConn(feed.File, *state.SCTP)
		} else {
			conn, err = net.FileConn(feed.File)
		}
		if err != nil {
			return err
		}
		if _, tcp := conn.(*net.TCPConn); !tcp && state.SCTP == nil || conn.RemoteAddr().String() != state.Stream.Remote || conn.LocalAddr().String() != state.Stream.Local {
			_ = conn.Close()
			return client.ErrHandoff
		}
		state.Stream.Conn = conn
		// Reserve the subscription before any restored station can submit.
		// The hub read loop waits for all local subscriptions to be installed
		up.inherited = &inheritedFeed{savedFeed: state, queue: subscribeFeed(state.Group)}
		return nil
	}
	return client.ErrHandoff
}
