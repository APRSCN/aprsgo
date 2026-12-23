package listener

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/network/sctpstream"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsgo/internal/security"
	"github.com/APRSCN/aprsgo/internal/upgrade"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/filter"
	"github.com/APRSCN/aprsutils/wire"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// RestoreSessions rechecks each connection against the newly started
// listeners. Register all surviving subscriptions before replaying any input
func RestoreSessions(sessions *upgrade.Sessions) (int, error) {
	defer sessions.Close()
	var state restartState
	if err := json.Unmarshal(sessions.State, &state); err != nil {
		return 0, fmt.Errorf("decode sessions: %w", err)
	}
	if len(state.Sessions) != len(sessions.Files) {
		return 0, errors.New("session count does not match descriptors")
	}
	dataplane.Default.Restore(state.History)
	historydb.Positions.Restore(state.Positions, state.PositionPressure)
	byKey := make(map[string]*listenerPort)
	for _, l := range snapshotListeners() {
		byKey[l.key()] = l
	}
	ready := make(chan struct{})
	defer close(ready)
	count := 0
	for i, saved := range state.Sessions {
		file := sessions.Files[i]
		err := saved.restore(byKey[saved.Listener], file, ready)
		_ = file.Close()
		if err != nil {
			logger.L.Warn("Skipped incompatible client during restart", zap.Error(err))
			continue
		}
		count++
	}
	return count, nil
}

func (saved savedSession) restore(l *listenerPort, file *os.File, ready <-chan struct{}) error {
	if l == nil || l.tcpServer == nil || l.tlsConfig != nil || (l.Protocol == "sctp") != (saved.SCTP != nil) || l.is2 && !saved.Binary ||
		saved.Binary && !l.is2 && !l.upgrade || !aprsutils.ValidateCallsign(saved.Call) ||
		!security.LoginAllowed(saved.Call) || len(saved.Pending) > wire.MaxCommandLength*2+is2.MaxFrame+2 ||
		time.Since(saved.LastActive) > clientTimeoutDur() {
		return errors.New("session is no longer eligible")
	}
	var conn net.Conn
	var err error
	if saved.SCTP != nil {
		conn, err = sctpstream.FileConn(file, *saved.SCTP)
	} else {
		conn, err = net.FileConn(file)
	}
	if err != nil {
		return err
	}
	if _, ok := conn.(*net.TCPConn); !ok && saved.SCTP == nil || conn.RemoteAddr().String() != saved.Remote || conn.LocalAddr().String() != saved.Local || !l.acl.Allow(saved.Remote) {
		_ = conn.Close()
		return errors.New("session address or permission changed")
	}
	s := l.tcpServer
	c := s.newSession(conn, l)
	registered, started := false, false
	defer func() {
		if !started {
			c.Close()
			c.wg.Wait()
			if registered {
				s.unregister(c)
			}
		}
	}()
	compiled, err := c.compileFilter(saved.Filter)
	if err != nil {
		return err
	}
	c.callSign, c.software, c.version = saved.Call, saved.Software, saved.Version
	c.loggedIn, c.verified = true, saved.Verified
	c.quirks = c.quirks || legacyWeatherClient(saved.Software)
	c.uptime, c.lastActive = saved.Since, saved.LastActive
	c.filter, c.compiledFilter = compiled.String(), compiled
	c.position, c.positionKnown = filter.Position{Lat: saved.Lat, Lon: saved.Lon}, saved.PositionKnown
	c.serverMessageID = saved.ServerMessageID
	c.heard.Restore(saved.Heard)
	c.courtesy.Restore(saved.Courtesy)
	if len(saved.Metadata) > 0 {
		c.metadata = new(pb.ISPacket)
		if err := proto.Unmarshal(saved.Metadata, c.metadata); err != nil {
			return err
		}
	}
	if saved.Verified {
		c.verification = pb.VerificationStatus_WEAK
	}
	if err := s.register(c); err != nil {
		return fmt.Errorf("restore client: %w", err)
	}
	registered = true
	if saved.Verified {
		setNoDelay(conn)
		dataplane.Logins.Add(c.origin.Session, c.callSign)
		if old := claimLogin(c); old != nil {
			old.Close()
		}
	}
	if saved.UDP != 0 {
		c.mu.Lock()
		ok := c.attachUDP(saved.UDP)
		c.mu.Unlock()
		if !ok {
			return errors.New("restored UDP feed unavailable")
		}
	}
	c.startWriter()
	if saved.Binary {
		if err := c.startIS2(false); err != nil {
			return err
		}
	}
	c.startHeartbeat()
	if !c.startDelivery() {
		return net.ErrClosed
	}
	s.wg.Add(1)
	started = true
	go func() {
		defer s.wg.Done()
		defer s.unregister(c)
		<-ready
		c.readFrom(conn, saved.Pending)
		c.Close()
		c.wg.Wait()
	}()
	return nil
}
