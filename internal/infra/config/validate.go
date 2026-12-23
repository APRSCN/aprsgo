package config

import (
	"fmt"
	"math"
	"net"
	"net/netip"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/APRSCN/aprsgo/internal/pkg/acl"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/filter"
)

// Validate checks configuration values without binding sockets or resolving DNS.
// Transport preparation subsequently verifies local resources and certificates.
func Validate(c StaticConfig) error {
	if !aprsutils.ValidateCallsign(c.Server.ID) {
		return fmt.Errorf("server.id: invalid callsign")
	}
	if c.Server.Passcode != "" {
		pass, err := strconv.Atoi(c.Server.Passcode)
		if err != nil || pass < 0 || pass > 32767 {
			return fmt.Errorf("server.passcode: expected an integer from 0 to 32767")
		}
	}
	if len(c.Server.LoginBanner) > 128 || strings.ContainsAny(c.Server.LoginBanner, "\r\n\x00") {
		return fmt.Errorf("invalid login banner")
	}
	if len(c.Server.Uplinks) > 0 && c.Server.Passcode == "" {
		return fmt.Errorf("server.passcode is required for uplinks")
	}
	if err := validateSettings(c); err != nil {
		return err
	}
	if c.Server.MaxClients < 0 {
		return fmt.Errorf("server.max_clients must be nonnegative")
	}
	for name, value := range map[string]int{"buff_size": c.Server.BuffSize, "client_timeout": c.Server.ClientTimeout, "login_timeout": c.Server.LoginTimeout, "upstream_timeout": c.Server.UpstreamTimeout} {
		limit := int64(math.MaxInt64 / int64(time.Second))
		if name == "buff_size" {
			limit = int64(math.MaxInt / 1024)
		}
		if value < 0 || int64(value) > limit {
			return fmt.Errorf("server.%s: negative or overflowing value", name)
		}
	}
	if q := c.Server.QProtocolID; q != "" && (len(q) != 1 || q[0] < 'A' || q[0] > 'Z') {
		return fmt.Errorf("server.q_protocol_id must be one uppercase ASCII letter")
	}
	for _, binding := range []struct {
		value string
		ipv4  bool
	}{{c.Server.UplinkBindV4, true}, {c.Server.UplinkBindV6, false}} {
		if binding.value == "" {
			continue
		}
		ip := net.ParseIP(binding.value)
		if ip == nil || (ip.To4() != nil) != binding.ipv4 {
			return fmt.Errorf("uplink bind address %q has the wrong address family", binding.value)
		}
	}
	if err := endpoint(c.Server.Status.Host, c.Server.Status.Port, true); err != nil {
		return fmt.Errorf("server.status: %w", err)
	}
	if err := validateUplinks(c); err != nil {
		return err
	}
	if err := validateBindings(c); err != nil {
		return err
	}
	if c.Log.MaxSize < 0 || c.Log.MaxBackups < 0 || c.Log.MaxAge < 0 {
		return fmt.Errorf("log rotation limits must be nonnegative")
	}
	return nil
}

func validateBindings(c StaticConfig) error {
	binds := make(bindSet)
	for _, endpoints := range [][]Endpoint{{c.Server.Status}, c.Server.HTTPStatus, c.Server.HTTPUpload} {
		for _, ep := range endpoints {
			if err := binds.reserve("tcp", ep.Host, ep.Port); err != nil {
				return err
			}
		}
	}
	for _, l := range c.Server.Listeners {
		if err := validateListener(l); err != nil {
			return fmt.Errorf("listener %q: %w", l.Name, err)
		}
		for _, host := range strings.Split(l.Host, ",") {
			if err := binds.reserve(l.Protocol, host, l.Port); err != nil {
				return err
			}
		}
	}
	groups := append([]PeerGroupConfig{c.Server.Peer}, c.Server.PeerGroups...)
	for _, group := range groups {
		if len(group.Peers) == 0 {
			continue
		}
		if err := endpoint(group.Host, group.Port, true); err != nil {
			return fmt.Errorf("peer group %q: %w", group.Name, err)
		}
		if err := binds.reservePeers(group); err != nil {
			return err
		}
		for _, peer := range group.Peers {
			if !aprsutils.ValidateCallsign(peer.ID) {
				return fmt.Errorf("peer %q: invalid server ID", peer.Name)
			}
			if peer.Protocol != "" && peer.Protocol != "tcp" && peer.Protocol != "udp" {
				return fmt.Errorf("peer %q: unsupported protocol", peer.Name)
			}
			if err := endpoint(peer.Host, peer.Port, false); err != nil {
				return fmt.Errorf("peer %q: %w", peer.Name, err)
			}
		}
	}
	return nil
}

func validateUplinks(c StaticConfig) error {
	for _, up := range c.Server.Uplinks {
		if (up.Mode == "multiro") != (c.Server.Uplinks[0].Mode == "multiro") || up.Mode == "multiro" && up.Group != "" {
			return fmt.Errorf("multiro requires exclusively ungrouped, read-only uplinks")
		}
		if up.Protocol != "tcp" && !(up.Protocol == "sctp" && runtime.GOOS == "linux") || (up.Mode != "full" && up.Mode != "fullfeed" && up.Mode != "ro" && up.Mode != "multiro") {
			return fmt.Errorf("uplink %q: unsupported mode or protocol", up.Name)
		}
		if up.CRL != "" && up.CA == "" {
			return fmt.Errorf("uplink %q: tlscrl defined without tlsca", up.Name)
		}
		if up.TLS {
			if (up.Key == "") != (up.Cert == "") || up.Protocol != "tcp" {
				return fmt.Errorf("uplink %q: TLS requires TCP and a complete certificate pair when configured", up.Name)
			}
		} else if up.Key != "" || up.Cert != "" || up.CA != "" || up.ServerName != "" {
			return fmt.Errorf("uplink %q: certificate settings require TLS", up.Name)
		}
		if err := endpoint(up.Host, up.Port, false); err != nil {
			return fmt.Errorf("uplink %q: %w", up.Name, err)
		}
	}
	return nil
}

func endpoint(host string, port int, local bool) error {
	if port < 0 || port > 65535 || (!local && port == 0) {
		return fmt.Errorf("port outside allowed range")
	}
	if (!local && host == "") || strings.ContainsAny(host, "\r\n\x00\t ,/") {
		return fmt.Errorf("invalid host %q", host)
	}
	if strings.Contains(host, ":") {
		if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err != nil {
			return fmt.Errorf("invalid IP address %q", host)
		}
	}
	if strings.ContainsAny(host, "[]") && !(strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && net.ParseIP(host[1:len(host)-1]) != nil) {
		return fmt.Errorf("invalid bracketed IP %q", host)
	}
	return nil
}

func validateListener(l ListenerConfig) error {
	switch l.Mode {
	case "client", "igate", "userfilter", "clientonly", "fullfeed", "dupefeed", "udpsubmit":
	default:
		return fmt.Errorf("unsupported mode %q", l.Mode)
	}
	if l.Mode == "udpsubmit" && l.Protocol != "udp" {
		return fmt.Errorf("udpsubmit requires UDP")
	}
	if l.Protocol != "tcp" && l.Protocol != "udp" && l.Protocol != "sctp" {
		return fmt.Errorf("unsupported protocol %q", l.Protocol)
	}
	if err := validateHosts(l); err != nil {
		return err
	}
	if l.MaxClients < 0 || l.IBufSize < 0 || l.OBufSize < 0 || l.IBufSize > math.MaxInt/1024 || l.OBufSize > math.MaxInt/1024 {
		return fmt.Errorf("negative or overflowing limit")
	}
	if _, err := filter.CompileChecked(l.Filter); err != nil {
		return fmt.Errorf("filter: %w", err)
	}
	if _, err := acl.Compile(l.ACL); err != nil {
		return fmt.Errorf("ACL: %w", err)
	}
	if l.IS2 && l.Protocol == "udp" {
		return fmt.Errorf("IS2 listeners require a stream transport")
	}
	if l.CRL != "" && l.ClientCA == "" {
		return fmt.Errorf("tlscrl defined without tlsca")
	}
	if l.RequireClientCert && l.ClientCA == "" {
		return fmt.Errorf("requiring client certificates needs a client CA")
	}
	if l.TLS {
		if l.Protocol != "tcp" || l.Cert == "" || l.Key == "" {
			return fmt.Errorf("TLS requires TCP, cert and key")
		}
	} else if l.Cert != "" || l.Key != "" || l.ClientCA != "" {
		return fmt.Errorf("certificate settings require TLS")
	}
	return nil
}

func validateHosts(l ListenerConfig) error {
	if l.Protocol == "sctp" && runtime.GOOS != "linux" {
		return fmt.Errorf("SCTP is only supported on Linux")
	}
	if !strings.Contains(l.Host, ",") {
		return endpoint(l.Host, l.Port, true)
	}
	if l.Protocol != "sctp" {
		return fmt.Errorf("an address list is only supported on an SCTP listener")
	}
	seen := make(map[netip.Addr]bool)
	for _, host := range strings.Split(l.Host, ",") {
		if err := endpoint(host, l.Port, true); err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return err
		}
		ip = ip.Unmap()
		if ip.IsUnspecified() {
			return fmt.Errorf("a wildcard address can not be in an address list")
		}
		if seen[ip] {
			return fmt.Errorf("listener has an address twice")
		}
		seen[ip] = true
	}
	return nil
}

func validateSettings(c StaticConfig) error {
	s := &c.Server
	if s.HTTPMaxClients < 0 || s.WorkerThreads < 0 || s.WorkerThreads > 1024 || s.FileLimit < 0 ||
		s.StatsInterval < 0 || s.StatsInterval > 86400 || s.ExpiryInterval < 0 || s.ExpiryInterval > 86400 ||
		s.LastPositionCache < 0 || int64(s.LastPositionCache) > math.MaxInt64/int64(time.Second) {
		return fmt.Errorf("invalid service interval or resource limit")
	}
	for _, patterns := range [][]string{s.DisallowSourceCall, s.DisallowLoginCall, s.DisallowIGateCall} {
		for _, pattern := range patterns {
			if _, err := path.Match(pattern, ""); err != nil || pattern == "" {
				return fmt.Errorf("invalid callsign pattern %q", pattern)
			}
		}
	}
	for id, key := range s.PeerKeys {
		if id < 0 || id >= 16 || key == "" {
			return fmt.Errorf("invalid peer key or ID")
		}
	}
	if s.PeerKeyTransmit < 0 || s.PeerKeyTransmit >= 16 {
		return fmt.Errorf("invalid transmit key ID")
	}
	seen := make(map[Endpoint]bool)
	for _, endpoints := range [][]Endpoint{s.HTTPStatus, s.HTTPUpload} {
		for _, ep := range endpoints {
			if err := endpoint(ep.Host, ep.Port, true); err != nil {
				return fmt.Errorf("HTTP endpoint: %w", err)
			}
			if seen[ep] {
				return fmt.Errorf("duplicate HTTP endpoint")
			}
			seen[ep] = true
		}
	}
	if len(seen) > 0 && s.Status != (Endpoint{}) {
		return fmt.Errorf("cannot mix combined status and separate HTTP endpoints")
	}
	if c.Log.Name != "" && !ValidLogName(c.Log.Name) {
		return fmt.Errorf("invalid log name")
	}
	switch c.Log.Output {
	case "", "file", "stderr", "stdout":
	case "syslog":
		if runtime.GOOS == "windows" {
			return fmt.Errorf("syslog unavailable on this platform")
		}
	default:
		return fmt.Errorf("unsupported log output")
	}
	switch c.Log.Level {
	case "", "debug", "info", "notice", "warning", "warn", "error", "err", "crit", "critical", "alert", "emerg":
	default:
		return fmt.Errorf("unsupported log level")
	}
	return nil
}

// ValidLogName permits a short instance identifier without path components.
func ValidLogName(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && (c == '-' || c == '_' || c == '.') {
			continue
		}
		return false
	}
	return true
}
