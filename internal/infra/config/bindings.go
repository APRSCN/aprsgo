package config

import (
	"fmt"
	"net/netip"
	"strings"
)

type socketKey struct {
	protocol string
	port     int
}

// Aliases of a numeric address describe the same socket. Leave DNS lookups
// to the bind stage so an offline check never sends queries.
func canonicalHost(host string) string {
	host = strings.Trim(host, "[]")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

type bindSet map[socketKey][]string

func (b bindSet) reserve(proto, host string, port int) error {
	if port == 0 {
		return nil
	}
	key := socketKey{proto, port}
	host = canonicalHost(host)
	for _, previous := range b[key] {
		if conflicts(host, previous) {
			return fmt.Errorf("conflicting %s bindings on port %d (%q and %q)", proto, port, previous, host)
		}
	}
	b[key] = append(b[key], host)
	return nil
}

func conflicts(a, b string) bool {
	if a == b || a == "" || b == "" || a == "::" || b == "::" {
		return true
	}
	if b == "0.0.0.0" {
		a, b = b, a
	}
	ip, _ := netip.ParseAddr(b)
	return a == "0.0.0.0" && ip.Is4()
}

func (b bindSet) reservePeers(group PeerGroupConfig) error {
	protocols := make(map[string]bool)
	ids := make(map[string]bool)
	remotes := make(map[Endpoint]bool)
	for _, p := range group.Peers {
		proto := p.Protocol
		if proto == "" {
			proto = "udp"
		}
		if !protocols[proto] {
			if err := b.reserve(proto, group.Host, group.Port); err != nil {
				return err
			}
			protocols[proto] = true
		}
		id := strings.ToUpper(p.ID)
		remote := Endpoint{Host: canonicalHost(p.Host), Port: p.Port}
		if ids[id] || remotes[remote] {
			return fmt.Errorf("duplicate peer ID or address in group %q", group.Name)
		}
		ids[id], remotes[remote] = true, true
	}
	return nil
}
