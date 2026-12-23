package listener

import (
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/security"
	"github.com/APRSCN/aprsutils/filter"
	"go.uber.org/zap"
)

// A verified login replaces the previous verified session on any listener.
// Never call Close while holding this lock or the new session's mutex.
var verifiedClients = struct {
	sync.Mutex
	byCall map[string]*clientSession
}{byCall: make(map[string]*clientSession)}

func claimLogin(c *clientSession) *clientSession {
	verifiedClients.Lock()
	defer verifiedClients.Unlock()
	old := verifiedClients.byCall[c.callSign]
	verifiedClients.byCall[c.callSign] = c
	return old
}

func releaseLogin(c *clientSession) {
	if !c.verified {
		return
	}
	verifiedClients.Lock()
	defer verifiedClients.Unlock()
	if verifiedClients.byCall[c.callSign] == c {
		delete(verifiedClients.byCall, c.callSign)
	}
}

// handleLogin processes user login command
func (s *tcpServer) handleLogin(c *clientSession, packet string) {
	c.mu.Lock()
	loggedIn := c.loggedIn
	c.mu.Unlock()
	if loggedIn {
		_ = c.Send("# already logged in")
		return
	}
	req, err := parseLoginOptions(packet, c.quirks)
	if err != nil {
		if errors.Is(err, errMissingVersion) {
			_ = c.Send("# Invalid login: " + errMissingVersion.Error())
			return
		}
		_ = c.Send("# invalid login")
		return
	}
	if !security.LoginAllowed(req.callSign) {
		c.reject("Login by user not allowed")
		return
	}
	compiled, err := c.compileFilter(req.filter)
	if err != nil {
		_ = c.Send("# invalid filter: " + err.Error())
		return
	}
	c.finishLogin(req, compiled)
}

func (c *clientSession) finishLogin(req loginRequest, compiled *filter.Filter) {
	verified, byCert, old, err := c.commitLogin(req, compiled)
	if err != nil {
		if c.listenerConfig != nil && c.listenerConfig.requireCert && !c.closed.Load() {
			if c.binary.Load() {
				c.rejectIS2Certificate(err)
			} else {
				c.reject(certificateRefusal(err))
			}
		} else {
			c.Close()
		}
		return
	}

	logger.L.Info("Client logged in", zap.String("callsign", req.callSign), zap.Bool("verified", verified), zap.Bool("cert", byCert))
	if old != nil && old != c {
		old.noteClose("replaced by a verified login")
		old.Close()
	}
}

// commitLogin queues logresp before publishing loggedIn, so business output
// cannot precede the login response.
func (c *clientSession) commitLogin(req loginRequest, compiled *filter.Filter) (bool, bool, *clientSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return false, false, nil, net.ErrClosed
	}
	byPass := req.verified()
	byCert, err := c.authenticateCertificate(req.callSign)
	if err != nil {
		return false, false, nil, err
	}
	c.callSign, c.software, c.version = req.callSign, req.software, req.version
	c.filter, c.compiledFilter = compiled.String(), compiled
	c.quirks = c.quirks || legacyWeatherClient(req.software)
	c.verified = byPass || byCert
	verified := c.verified
	if byCert {
		c.verification = pb.VerificationStatus_STRONG
	} else if verified {
		c.verification = pb.VerificationStatus_WEAK
	}
	if verified {
		dataplane.Logins.Add(c.origin.Session, req.callSign)
		setNoDelay(c.conn)
	}

	if req.udpPort != 0 && !c.attachUDP(req.udpPort) {
		_ = c.Send("# No UDP service available on this port")
	}
	status := "unverified"
	if verified {
		status = "verified"
	}
	resp := fmt.Sprintf("# logresp %s %s, server %s\r\n", req.callSign, status, config.ServerID())
	if c.binary.Load() {
		err = c.sendFrame(&pb.IS2Message{Type: pb.IS2Message_LOGIN_REPLY, LoginReply: &pb.IS2LoginReply{Result: pb.IS2LoginReply_OK, Verified: c.verification}})
	} else {
		err = c.enqueue(outputLine{wire: []byte(resp), login: true})
	}
	c.loggedIn = err == nil
	if c.loggedIn && !c.startDeliveryLocked() {
		c.loggedIn = false
		return false, false, nil, net.ErrClosed
	}

	var old *clientSession
	if c.loggedIn && verified {
		old = claimLogin(c)
	}
	return verified, byCert, old, err
}
