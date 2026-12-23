package listener

import (
	"errors"
	"net/netip"
	"strings"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsgo/internal/security"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/qConstruct"
)

// Submit-related errors returned by ProcessSubmit so callers (UDP/HTTP) can
// distinguish failure modes and produce appropriate responses/statistics.
var (
	ErrSubmitParse     = errors.New("packet parse failure")
	ErrSubmitDuplicate = errors.New("duplicate packet")
	ErrSubmitQDrop     = errors.New("dropped by q-construct (loop/invalid)")
	ErrSubmitTooShort  = errors.New("packet too short")
)

// SubmitSource identifies the upload transport. Regional nodes apply the
// send-only Q rules to both authenticated transports
type SubmitSource int

const (
	// SubmitUDP marks a UDP submission (qAU by default)
	SubmitUDP SubmitSource = iota
	// SubmitHTTP marks a POST submission (qAC by default)
	SubmitHTTP
)

// ProcessSubmit validates, de-duplicates, q-processes and injects a single
// submitted packet originating from a connectionless endpoint (UDP/HTTP).
//
// callsign is the authenticated login from the submit envelope; verified
// indicates the passcode checked out. The function returns nil on success or
// one of the ErrSubmit* errors describing why the packet was not injected.
func ProcessSubmit(callsign string, verified bool, packet string, src SubmitSource) error {
	return processSubmit(callsign, verified, packet, src, netip.Addr{})
}

func processSubmit(callsign string, verified bool, packet string, src SubmitSource, remote netip.Addr) error {
	policy := security.Snapshot()
	if !verified || !aprsutils.ValidateCallsign(callsign) || !policy.LoginAllowed(callsign) {
		return errors.New("login not allowed")
	}
	packet = strings.TrimSuffix(strings.TrimSuffix(packet, "\n"), "\r")
	if len(packet) < 2 || !strings.Contains(packet, ">") {
		return ErrSubmitTooShort
	}

	connType := qConstruct.ConnectionVerified
	if policy.Regional() {
		connType = qConstruct.ConnectionSendOnly
	} else if src == SubmitUDP {
		connType = qConstruct.ConnectionDirectUDP
	}
	parsed, err := dataplane.Prepare(packet, qConstruct.QConfig{
		ClientLogin: callsign, ConnectionType: connType, IsVerified: verified,
	})
	if err != nil {
		if errors.Is(err, dataplane.ErrQDrop) {
			return ErrSubmitQDrop
		}
		return ErrSubmitParse
	}
	unique, err := dataplane.Default.PublishReceived(parsed, dataplane.Origin{Kind: dataplane.Downstream, Name: callsign}, is2.Reception{Verified: pb.VerificationStatus_WEAK, Address: remote})
	if err != nil {
		return err
	}
	if !unique {
		return ErrSubmitDuplicate
	}
	return nil
}

// parseSubmitEnvelope splits a UDP/HTTP submit payload into the login line and
// the packet body. The envelope format is:
//
//	user CALL pass CODE vers SW VER\r\n
//	PACKET\r\n
//
// It returns the parsed login (callsign, verified) and the remaining packet
// lines. ok is false if no login line is present.
func parseSubmitEnvelope(payload string) (callsign string, verified bool, packets []string, ok bool) {
	// Split off the first line (login).
	idx := strings.IndexAny(payload, "\r\n")
	if idx < 0 {
		return "", false, nil, false
	}
	loginLine := payload[:idx]
	rest := payload[idx+1:]

	call, pass, ok := parseLoginLine(loginLine)
	if !ok {
		return "", false, nil, false
	}

	// Remaining non-empty lines are packets.
	for _, line := range strings.FieldsFunc(rest, func(c rune) bool { return c == '\r' || c == '\n' }) {
		if strings.TrimSpace(line) != "" {
			packets = append(packets, line)
		}
	}

	verified = aprsutils.Passcode(call) == pass
	return call, verified, packets, true
}

// SubmitEnvelopeResult describes the outcome of submitting a full envelope.
type SubmitEnvelopeResult struct {
	Accepted   int // packets successfully injected
	Rejected   int // packets rejected (parse/loop/dup/short)
	Overloaded int // subset of rejections caused by a full duplicate cache
}

// SubmitEnvelope parses a UDP/HTTP submit payload (login line + packets) and
// injects each packet. It returns an error only for envelope-level problems
// (missing login, bad callsign, failed passcode); per-packet rejections are
// counted in the result. Regional uploads use qAO or qAo
func SubmitEnvelope(payload string, src SubmitSource) (SubmitEnvelopeResult, error) {
	return SubmitFrom(payload, src, netip.Addr{})
}

// SubmitFrom takes the source address from the transport, never the envelope.
func SubmitFrom(payload string, src SubmitSource, remote netip.Addr) (SubmitEnvelopeResult, error) {
	var res SubmitEnvelopeResult

	call, verified, packets, ok := parseSubmitEnvelope(payload)
	if !ok {
		return res, errors.New("missing or invalid login envelope")
	}
	if !security.LoginAllowed(call) {
		return res, errors.New("login not allowed")
	}
	if !verified {
		return res, errors.New("invalid passcode")
	}
	if len(packets) == 0 {
		return res, errors.New("no packet data found")
	}

	for _, pkt := range packets {
		if err := processSubmit(call, true, pkt, src, remote); err != nil {
			res.Rejected++
			if errors.Is(err, historydb.ErrDupeCapacity) {
				res.Overloaded++
			}
			continue
		}
		res.Accepted++
	}
	return res, nil
}
