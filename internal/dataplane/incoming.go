package dataplane

import (
	"errors"
	"fmt"
	"strings"

	"github.com/APRSCN/aprsgo/internal/security"
	"github.com/APRSCN/aprsutils/parser"
	"github.com/APRSCN/aprsutils/qConstruct"
	"github.com/APRSCN/aprsutils/wire"
)

var (
	// ErrInvalidFrame marks malformed input or a packet that no longer fits
	// after Q processing.
	ErrInvalidFrame = errors.New("invalid APRS-IS frame")
	// ErrPolicyDrop indicates exclusion by a routing or admission rule.
	ErrPolicyDrop = errors.New("packet excluded by forwarding policy")
	// ErrQDrop indicates a loop or another rejection by the Q algorithm.
	ErrQDrop = errors.New("packet excluded by Q processing")
	// ErrServerMessage marks a local command that must never enter the relay
	// queue.
	ErrServerMessage = errors.New("message addressed to local server")
)

// Prepare applies the same admission rules to TCP, submit, upstream and peer
// traffic. It never updates history or dedup state; rejected packets cannot
// poison the shared duplicate window.
func Prepare(raw string, qcfg qConstruct.QConfig) (parser.Parsed, error) {
	policy := security.Snapshot()
	p, err := validate(raw, policy)
	if err != nil {
		return p, err
	}
	if policy.Regional() && !regionalPath(p.Path, qcfg.ConnectionType == qConstruct.ConnectionDirectUDP) {
		return p, ErrQDrop
	}
	qcfg.ServerLogin = policy.ServerID()
	qcfg.QProtocolID = policy.QProtocolID()
	qcfg.DisallowOtherProtocols = policy.DisallowOtherQProtocols()
	q, err := qConstruct.QConstructWithPolicy(p, &qcfg, qConstruct.TransitPolicy{
		DisallowUnverified: policy.DisallowUnverified(),
		IsLocalLogin:       Logins.Contains,
	})
	if err != nil || q.ShouldDrop || q.IsLoop {
		return p, fmt.Errorf("%w: %s", ErrQDrop, q.DropReason)
	}
	if !policy.IGateAllowed(q.Path) {
		return p, ErrPolicyDrop
	}
	rewritten, err := qConstruct.Replace(p.Raw, p.To, q.Path)
	if err != nil {
		return p, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	if err := wire.ValidatePacket(rewritten); err != nil {
		return p, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	// Reserve the final byte of the packet buffer for NUL in directive mode
	if policy.DirectiveMode() && len(rewritten) >= wire.MaxPacketLength {
		return p, fmt.Errorf("%w: %w", ErrInvalidFrame, wire.ErrTooLong)
	}
	p.Raw, p.Path = rewritten, q.Path
	if strings.EqualFold(p.Addressee, "SERVER") {
		return p, ErrServerMessage
	}
	return p, nil
}

// Inspect the original path before a local or UDP submission replaces it.
// Leave room for new Q types while excluding ambiguous routes, foreign
// protocol IDs and commands that must terminate at this server
func regionalPath(hops []string, udp bool) bool {
	found := false
	for i, hop := range hops {
		if len(hop) != 3 || hop[0] != 'q' {
			continue
		}
		kind := hop[2]
		if found || hop[1] != 'A' || kind == 'Z' || !(kind >= 'A' && kind <= 'Z' || kind >= 'a' && kind <= 'z') {
			return false
		}
		if udp && len(hops)-i-1 > 1 {
			return false
		}
		found = true
	}
	return true
}

// Validate checks a frame and its forwarding restrictions without rewriting Q.
func Validate(raw string) (parser.Parsed, error) {
	return validate(raw, security.Snapshot())
}

func validate(raw string, policy security.Policy) (parser.Parsed, error) {
	if policy.DirectiveMode() && len(raw) < 8 {
		return parser.Parsed{}, ErrInvalidFrame
	}
	if err := wire.ValidatePacket(raw); err != nil {
		return parser.Parsed{}, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	if policy.Regional() {
		var err error
		if raw, err = normaliseAEA(raw); err != nil {
			return parser.Parsed{}, err
		}
	}
	// Header fields are published only after header validation. Unsupported
	// payloads may transit, but malformed recognised envelopes may not.
	outer, err := parser.Parse(raw)
	if outer.To == "" || errors.Is(err, parser.ErrThirdParty) {
		return outer, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	for p, depth := &outer, 0; p != nil; p, depth = p.SubPacket, depth+1 {
		if depth > parser.MaxThirdPartyDepth {
			return outer, fmt.Errorf("%w: third-party nesting limit", ErrInvalidFrame)
		}
		if depth > 0 && len(p.Path) < 2 {
			return outer, fmt.Errorf("%w: third-party path needs network and gateway", ErrInvalidFrame)
		}
		if !policy.ValidPacketCalls(p.From, p.To) {
			return outer, ErrInvalidFrame
		}
		if !policy.SourceAllowed(p.From) {
			return outer, ErrPolicyDrop
		}
		for _, hop := range p.Path {
			if strings.HasPrefix(hop, "NOGATE") || strings.HasPrefix(hop, "RFONLY") {
				return outer, ErrPolicyDrop
			}
			if depth > 0 && (strings.HasPrefix(hop, "TCPIP") || strings.HasPrefix(hop, "TCPXX")) {
				return outer, ErrPolicyDrop
			}
			if policy.DisallowUnverified() && (strings.HasPrefix(hop, "TCPXX") || hop == "qAX") {
				return outer, ErrPolicyDrop
			}
		}
		_, body, _ := strings.Cut(p.Raw, ":")
		if body == "" && depth > 0 && policy.DirectiveMode() {
			continue
		}
		if body == "" {
			return outer, ErrInvalidFrame
		}
		if body[0] == '?' {
			return outer, ErrPolicyDrop
		}
		if strings.HasPrefix(body, "DX de ") {
			return outer, ErrPolicyDrop
		}
		switch strings.ToUpper(p.Addressee) {
		case "JAVAMSG", "JAVATITLE", "JAVATITL2", "USERLIST", "KIPSS":
			return outer, ErrPolicyDrop
		}
	}
	return outer, nil
}
