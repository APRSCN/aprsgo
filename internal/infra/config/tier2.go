package config

import (
	"errors"
	"fmt"
	"net/mail"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/APRSCN/aprsgo/internal/pkg/acl"
	"github.com/APRSCN/aprsutils"
)

// ErrTier2Profile marks a failure of the local regional server profile.
var ErrTier2Profile = errors.New("regional server configuration incomplete")

// ValidateTier2 applies the optional regional leaf policy to an otherwise
// validated configuration. It neither contacts a hub nor establishes that
// an operator has permission to use it. Diagnostics omit credentials.
func ValidateTier2(c StaticConfig) error {
	s := &c.Server
	var issues []string
	id, _, _ := strings.Cut(s.ID, "-")
	if !aprsutils.ValidateLoginCallsign(s.ID) || strings.ToUpper(s.ID) != s.ID || len(id) < 3 ||
		id == "NOCALL" || id == "N0CALL" || id == "SERVER" || id == "MYCALL" || id == "CHANGE" {
		issues = append(issues, "set the assigned server ID")
	}
	if pass, err := strconv.Atoi(s.Passcode); err != nil || pass != aprsutils.Passcode(s.ID) {
		issues = append(issues, "passcode does not match the server ID")
	}
	if name := strings.TrimSpace(c.Admin.Name); name == "" || strings.EqualFold(name, "change me") || !contactAddress(c.Admin.Email) {
		issues = append(issues, "supply an operator name and contact email")
	}
	if s.LoginBanner != "" {
		issues = append(issues, "remove the custom software identity")
	}
	if s.QProtocolID != "" && s.QProtocolID != "A" || !s.DisallowOtherQProtocols || !s.DisallowUnverified {
		issues = append(issues, "require protocol A and exclude unverified transit")
	}
	if excludesAllCalls(s.DisallowLoginCall, 1) || excludesAllCalls(s.DisallowSourceCall, 3) || excludesAllQ(s.DisallowIGateCall) {
		issues = append(issues, "remove blanket login, packet source or protocol A exclusions")
	}
	if !slices.ContainsFunc(s.Listeners, ListenerConfig.RegionalFilter) {
		issues = append(issues, "provide a non-loopback client-defined filter port on TCP 14580")
	}
	if s.Status.Port == 0 && !hasStatusPort(s.HTTPStatus) {
		issues = append(issues, "provide a status endpoint")
	}
	if !singleFeed(s.Uplinks) {
		issues = append(issues, "configure one full uplink group with assigned hub addresses only")
	}
	if hasPeers(c) {
		issues = append(issues, "remove mesh peers from the regional leaf configuration")
	}
	if len(issues) > 0 {
		return fmt.Errorf("%w: %s", ErrTier2Profile, strings.Join(issues, ", "))
	}
	return nil
}

// A pure wildcard expression can cover every valid identifier length.
// Ordinary station exclusions remain an operator decision
func excludesAllCalls(patterns []string, shortest int) bool {
	for _, pattern := range patterns {
		if strings.Trim(pattern, "*?") == "" && strings.Contains(pattern, "*") && strings.Count(pattern, "?") <= shortest {
			return true
		}
	}
	return false
}

// The IGate matcher also inspects the three-byte Q construct itself.
// Check the full alphabet so new protocol A variants remain possible
func excludesAllQ(patterns []string) bool {
	for kind := 'A'; kind <= 'Z'; kind++ {
		field := "QA" + string(kind)
		if !slices.ContainsFunc(patterns, func(pattern string) bool {
			ok, _ := path.Match(strings.ToUpper(pattern), field)
			return ok
		}) {
			return false
		}
	}
	return true
}

func contactAddress(text string) bool {
	addr, err := mail.ParseAddress(text)
	if err != nil {
		return false
	}
	_, domain, _ := strings.Cut(addr.Address, "@")
	domain = canonicalHost(domain)
	return strings.Contains(domain, ".") && validDNSName(domain) && !placeholderHost(domain)
}

func placeholderHost(host string) bool {
	switch host {
	case "", "localhost", "example.net", "example.com", "example.org", "invalid", "test", "example":
		return true
	}
	for _, suffix := range []string{".invalid", ".localhost", ".test", ".example", ".example.org", ".example.com", ".example.net"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func localOnly(host string) bool {
	name := canonicalHost(host)
	ip, _ := netip.ParseAddr(name)
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || name == "localhost" || strings.HasSuffix(name, ".localhost")
}

// RegionalFilter reports whether the port can admit remote APRS-IS clients
// with user-defined filters. DNS and external reachability are checked separately.
func (l ListenerConfig) RegionalFilter() bool {
	if l.Port != 14580 || l.Protocol != "tcp" || l.TLS || l.IS2 || l.Filter != "" || localOnly(l.Host) {
		return false
	}
	if l.Mode != "client" && l.Mode != "igate" && l.Mode != "userfilter" {
		return false
	}
	host := canonicalHost(l.Host)
	bind, err := netip.ParseAddr(host)
	if l.Host != "" && err != nil && (!validDNSName(host) || placeholderHost(host)) {
		return false
	}
	list, err := acl.Compile(l.ACL)
	return err == nil && list.AllowsRemote(bind)
}

// Only DNS host labels are accepted, including ASCII-encoded international
// names. Do not interpret an invalid numeric IP as a DNS alternative.
func validDNSName(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	letter := false
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			switch {
			case r >= 'a' && r <= 'z':
				letter = true
			case r >= '0' && r <= '9', r == '-':
			default:
				return false
			}
		}
	}
	return letter
}

func hasStatusPort(ports []Endpoint) bool {
	for _, ep := range ports {
		if ep.Port > 0 {
			return true
		}
	}
	return false
}

// These DNS names distribute end users or lead directly to the core. The
// configured upstream should be a hub agreed with the network operators.
func hubCandidate(host string) bool {
	host = canonicalHost(host)
	switch host {
	case "asia.aprs2.net", "aunz.aprs2.net", "euro.aprs2.net", "noam.aprs2.net", "soam.aprs2.net", "rotate.aprs2.net", "rotate.aprs.net", "rotate.aprs-is.net":
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !ip.IsGlobalUnicast() {
			return false
		}
		for _, prefix := range []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "2001:db8::/32", "3fff::/20"} {
			block, _ := netip.ParsePrefix(prefix)
			if block.Contains(ip) {
				return false
			}
		}
		return true
	}
	return validDNSName(host) && !placeholderHost(host)
}

func singleFeed(uplinks []UplinkConfig) bool {
	if len(uplinks) == 0 {
		return false
	}
	group := uplinks[0].GroupName()
	type route struct {
		host, protocol string
		port           int
	}
	seen := make(map[route]bool, len(uplinks))
	for _, u := range uplinks {
		key := route{canonicalHost(u.Host), u.Protocol, u.Port}
		if seen[key] || !u.Writable() || group != u.GroupName() || !hubCandidate(u.Host) {
			return false
		}
		seen[key] = true
	}
	return true
}

// GroupName returns the failover group of a regular (non-multiro) uplink.
func (u UplinkConfig) GroupName() string {
	if u.Group == "" {
		return "default"
	}
	return u.Group
}

// Writable reports whether this feed carries local packets upstream.
func (u UplinkConfig) Writable() bool {
	return u.Mode == "full" || u.Mode == "fullfeed"
}

func hasPeers(c StaticConfig) bool {
	if len(c.Server.Peer.Peers) > 0 {
		return true
	}
	for _, g := range c.Server.PeerGroups {
		if len(g.Peers) > 0 {
			return true
		}
	}
	return false
}

// Tier2Warnings lists deployment checks that depend on the operator's network
// or resource limits and cannot be decided solely from the configuration.
func Tier2Warnings(c StaticConfig) []string {
	s := &c.Server
	var warnings []string
	externalStatus := s.Status.Port == 14501 && !localOnly(s.Status.Host)
	for _, ep := range s.HTTPStatus {
		externalStatus = externalStatus || ep.Port == 14501 && !localOnly(ep.Host)
	}
	if !externalStatus {
		warnings = append(warnings, "verify the status proxy or monitoring route to port 14501")
	}
	for _, l := range s.Listeners {
		if l.Port == 14580 && l.Protocol == "tcp" && len(l.ACL) > 0 {
			warnings = append(warnings, "verify that the client ACL allows intended public users")
			break
		}
	}
	// In-place upgrades briefly duplicate the stream descriptors
	httpLimit := c.HTTPClientLimit()
	spare := s.FileLimit - httpLimit
	if s.MaxClients == 0 || spare < 50 || (spare-50)/2 < s.MaxClients {
		warnings = append(warnings, fmt.Sprintf("verify file descriptor headroom for live upgrades and uplinks (FileLimit %d, MaxClients %d, effective HTTPMaxClients %d)", s.FileLimit, s.MaxClients, httpLimit))
	}
	if len(s.Uplinks) == 1 {
		warnings = append(warnings, "confirm hub failover arrangements with the operator")
	}
	return warnings
}
