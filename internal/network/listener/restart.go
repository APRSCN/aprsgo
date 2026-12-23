package listener

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/network/sctpstream"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/APRSCN/aprsutils/wire"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// A reader stops at a packet boundary, or saves the interrupted input. Once
// all such readers are parked, a marker through each delivery and output
// queue puts the writer between complete wire frames
type sessionPause struct {
	c              *clientSession
	ready, drained chan struct{}
	resume         <-chan struct{}
	pending        []byte
}

type restartState struct {
	History          dataplane.History   `json:"history"`
	Sessions         []savedSession      `json:"sessions"`
	Positions        []historydb.Station `json:"positions"`
	PositionPressure bool                `json:"position_pressure,omitempty"`
}

type savedSession struct {
	SCTP            *sctpstream.State   `json:"sctp,omitempty"`
	Listener        string              `json:"listener"`
	Remote          string              `json:"remote"`
	Local           string              `json:"local"`
	Call            string              `json:"call"`
	Software        string              `json:"software"`
	Version         string              `json:"version"`
	Verified        bool                `json:"verified"`
	Binary          bool                `json:"binary"`
	Filter          string              `json:"filter"`
	PositionKnown   bool                `json:"position_known"`
	Lat             float64             `json:"lat"`
	Lon             float64             `json:"lon"`
	UDP             uint16              `json:"udp"`
	Since           time.Time           `json:"since"`
	LastActive      time.Time           `json:"last_active"`
	ServerMessageID uint32              `json:"server_message_id"`
	Pending         []byte              `json:"pending,omitempty"`
	Metadata        []byte              `json:"metadata,omitempty"`
	Heard           []historydb.Station `json:"heard,omitempty"`
	Courtesy        []historydb.Station `json:"courtesy,omitempty"`
}

func (c *clientSession) pauseInput(reader *wire.Reader, frame []byte) bool {
	req := c.handoff.Load()
	if req == nil {
		return false
	}
	req.pending = reader.Pending(frame)
	close(req.ready)
	<-req.resume
	c.handoff.CompareAndSwap(req, nil)
	reader.Resume(req.pending)
	return true
}

func (c *clientSession) requestPause(resume <-chan struct{}) *sessionPause {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.conn.(syscall.Conn); !ok || !c.loggedIn || c.closed.Load() || c.subscription == nil {
		return nil
	}
	p := &sessionPause{c: c, ready: make(chan struct{}), drained: make(chan struct{}), resume: resume}
	if !c.handoff.CompareAndSwap(nil, p) {
		return nil
	}
	// The read loop checks handoff after installing each normal deadline
	if err := c.conn.SetReadDeadline(time.Now()); err != nil {
		c.handoff.CompareAndSwap(p, nil)
		return nil
	}
	return p
}

func (p *sessionPause) capture() (savedSession, *os.File, error) {
	c := p.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() || c.conn == nil {
		return savedSession{}, nil, nil
	}
	saved := savedSession{Listener: c.listenerConfig.key(), Remote: c.conn.RemoteAddr().String(), Local: c.conn.LocalAddr().String(),
		Call: c.callSign, Software: c.software, Version: c.version, Verified: c.verified, Binary: c.binary.Load(), Filter: c.filter,
		PositionKnown: c.positionKnown, Lat: c.position.Lat, Lon: c.position.Lon, UDP: c.udpDestination.Port(),
		Since: c.uptime, LastActive: c.lastActive, ServerMessageID: c.serverMessageID, Pending: p.pending,
		Heard: c.heard.Snapshot(), Courtesy: c.courtesy.Snapshot()}
	if c.metadata != nil {
		buf, err := proto.Marshal(c.metadata)
		if err != nil {
			return savedSession{}, nil, err
		}
		saved.Metadata = buf
	}
	if stream, ok := c.conn.(interface{ Snapshot() sctpstream.State }); ok {
		state := stream.Snapshot()
		saved.SCTP = &state
	}
	f, err := upgrade.DuplicateSocket(c.conn.(syscall.Conn))
	return saved, f, err
}

// FreezeSessions duplicates eligible TCP and SCTP connections for an exec. Unfinished
// logins and TLS connections reconnect normally because TLS state cannot be
// recovered from a descriptor. Release on every return from the exec attempt
func FreezeSessions(ctx context.Context) (upgrade.Sessions, func(), error) {
	resume := make(chan struct{})
	var pauses []*sessionPause
	var sessions upgrade.Sessions
	var releaseDispatch func()
	release := func() {
		sessions.Close()
		close(resume)
		if releaseDispatch != nil {
			releaseDispatch()
		}
	}
	fail := func(err error) (upgrade.Sessions, func(), error) {
		release()
		return upgrade.Sessions{}, nil, err
	}
	for _, l := range snapshotListeners() {
		if l.tcpServer == nil || l.tlsConfig != nil {
			continue
		}
		for _, c := range l.tcpServer.sessions() {
			if p := c.requestPause(resume); p != nil {
				pauses = append(pauses, p)
			}
		}
	}
	for _, p := range pauses {
		select {
		case <-p.ready:
		case <-p.c.outputStop:
		case <-ctx.Done():
			return fail(ctx.Err())
		}
	}
	releaseDispatch = dataplane.Default.PauseDispatch()
	for _, p := range pauses {
		if p.c.closed.Load() {
			continue
		}
		err := p.c.subscription.Barrier(ctx, func() { _ = p.c.enqueue(outputLine{pause: p}) })
		if err != nil && !errors.Is(err, net.ErrClosed) {
			return fail(err)
		}
	}
	var state restartState
	for _, p := range pauses {
		select {
		case <-p.c.outputStop:
			continue
		case <-p.drained:
		case <-ctx.Done():
			return fail(ctx.Err())
		}
		saved, file, err := p.capture()
		if err != nil {
			return fail(fmt.Errorf("duplicate client: %w", err))
		}
		if file != nil {
			state.Sessions = append(state.Sessions, saved)
			sessions.Files = append(sessions.Files, file)
		}
	}
	// A directive-mode restart resets the duplicate window. Regional
	// and native deployments retain the current 30-second window.
	cfg := config.Admission()
	state.History = dataplane.Default.Snapshot(!cfg.DirectiveMode || cfg.Tier2)
	state.Positions, state.PositionPressure = historydb.Positions.Snapshot()
	data, err := json.Marshal(state)
	if err != nil {
		return fail(err)
	}
	sessions.State = data
	logger.L.Info("Prepared stream sessions for in-place restart", zap.Int("sessions", len(state.Sessions)))
	return sessions, release, nil
}
