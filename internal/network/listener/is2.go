package listener

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/meta"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/security"
	"github.com/APRSCN/aprsgo/internal/security/trust"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
	"github.com/APRSCN/aprsutils/wire"
)

// The plaintext confirmation and the first binary frame are indivisible
// with respect to the heartbeat and output goroutines.
func (c *clientSession) startIS2(upgrade bool) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if upgrade {
		if err := c.enqueueLocked(outputLine{wire: []byte(is2.Hello + "\r\n")}); err != nil {
			return err
		}
	}
	c.binary.Store(true)
	return c.frameLocked(&pb.IS2Message{Type: pb.IS2Message_SERVER_SIGNATURE, ServerSignature: &pb.IS2ServerSignature{
		Username: config.ServerID(), AppName: meta.ENName, AppVersion: meta.Version,
	}})
}

func (c *clientSession) sendFrame(m *pb.IS2Message) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.frameLocked(m)
}

func (c *clientSession) frameLocked(m *pb.IS2Message) error {
	return c.enqueueIS2(m, false)
}

func (c *clientSession) enqueueIS2(m *pb.IS2Message, message bool) error {
	c.sequence++
	m.Sequence = c.sequence
	buf, err := is2.Marshal(m)
	if err != nil {
		return err
	}
	loggedIn := m.Type == pb.IS2Message_LOGIN_REPLY && m.LoginReply.GetResult() == pb.IS2LoginReply_OK
	return c.enqueueLocked(outputLine{wire: buf, frames: true, message: message, packets: uint64(len(m.IsPacket)),
		login: loggedIn, closeAfter: m.Type == pb.IS2Message_LOGIN_REPLY && !loggedIn})
}

func (c *clientSession) rejectIS2(code pb.IS2LoginReply_LoginResultReason, reason string) {
	c.noteClose(reason)
	if err := c.sendFrame(&pb.IS2Message{Type: pb.IS2Message_LOGIN_REPLY, LoginReply: &pb.IS2LoginReply{
		Result: pb.IS2LoginReply_FAIL, ResultCode: code, ResultMessage: reason,
	}}); err != nil {
		c.Close()
		return
	}
	c.awaitClosure()
}

func (c *clientSession) rejectIS2Certificate(err error) {
	code := pb.IS2LoginReply_CERT_VERIFICATION_FAIL
	switch {
	case errors.Is(err, trust.ErrNoCertificate):
		code = pb.IS2LoginReply_CERT_REQUIRED
	case errors.Is(err, trust.ErrIdentity):
		code = pb.IS2LoginReply_CERT_MISMATCH
	}
	c.rejectIS2(code, certificateRefusal(err))
}

func (c *clientSession) loginIS2(login *pb.IS2LoginRequest) {
	if login == nil || !aprsutils.ValidateCallsign(login.Username) {
		c.rejectIS2(pb.IS2LoginReply_INVALID_USERNAME, "Invalid username")
		return
	}
	call := strings.ToUpper(login.Username)
	if !security.LoginAllowed(call) {
		c.rejectIS2(pb.IS2LoginReply_USERNAME_NOT_ALLOWED, "Login by user not allowed")
		return
	}
	req := loginRequest{callSign: call, software: login.AppName, version: login.AppVersion, passcode: -1}
	if p, err := strconv.ParseUint(login.Password, 10, 15); err == nil {
		req.passcode = int(p)
	}
	c.finishLogin(req, filter.Compile(""))
}

func (c *clientSession) parameterIS2(p *pb.IS2Parameter) error {
	if p == nil || p.Type != pb.IS2Parameter_PARAMETER_SET {
		return nil
	}
	spec := strings.TrimSpace(p.FilterString)
	result := pb.IS2Parameter_PARAMETER_FAILED
	c.mu.Lock()
	if c.mode == client.IGate && spec != "" && !strings.ContainsAny(spec, "\r\n\x00") {
		if strings.EqualFold(spec, "default") {
			spec = ""
		}
		if rule, err := filter.CompileChecked(spec); err == nil && len(spec) <= is2.MaxFrame-128 {
			c.compiledFilter, c.filter = rule, spec
			result = pb.IS2Parameter_PARAMETER_APPLIED
		}
	}
	active := c.filter
	err := c.sendFrame(&pb.IS2Message{Type: pb.IS2Message_PARAMETER, Parameter: &pb.IS2Parameter{
		Type: result, RequestId: p.RequestId, FilterString: active,
	}})
	c.mu.Unlock()
	return err
}

func (c *clientSession) readIS2(reader *wire.Reader) bool {
	before := reader.BytesRead()
	msg, partial, err := is2.ReadPartial(reader)
	c.updateCounters(func(s *metrics.Counters) { s.AddReceivedBytes(reader.BytesRead() - before) })
	if err != nil {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() && c.pauseInput(reader, partial) {
			return true
		}
		if errors.Is(err, is2.ErrFrame) {
			c.updateCounters(func(s *metrics.Counters) { s.AddReceivedErrors(1) })
			c.noteClose(err.Error())
		}
		return false
	}
	c.mu.Lock()
	c.lastActive = time.Now()
	loggedIn := c.loggedIn
	c.mu.Unlock()
	switch {
	case msg.Type == pb.IS2Message_KEEPALIVE_PING:
		p := msg.KeepalivePing
		switch p.GetPingType() {
		case pb.IS2KeepalivePing_REQUEST:
			err = c.sendFrame(is2.Ping(pb.IS2KeepalivePing_REPLY, p.RequestId, p.RequestData))
		case pb.IS2KeepalivePing_REPLY:
			c.probes.Reply(p.RequestId, time.Now())
		}
	case !loggedIn:
		if msg.Type != pb.IS2Message_LOGIN_REQUEST {
			return false
		}
		c.loginIS2(msg.LoginRequest)
	case msg.Type == pb.IS2Message_PARAMETER:
		err = c.parameterIS2(msg.Parameter)
	case msg.Type == pb.IS2Message_IS_PACKET:
		for _, p := range msg.IsPacket {
			c.updateCounters(func(s *metrics.Counters) { s.AddReceivedPackets(1) })
			raw := string(p.GetIsPacketData())
			if p.GetType() != pb.ISPacket_IS_PACKET || wire.ValidatePacket(raw) != nil {
				c.updateCounters(func(s *metrics.Counters) { s.AddReceivedErrors(1) })
				continue
			}
			if c.quirks {
				raw = normaliseHeader(strings.TrimLeft(raw, " "))
			}
			c.metadata = p
			c.server.handleAPRSData(c, raw)
			c.metadata = nil
		}
	}
	return err == nil && !c.closed.Load()
}
