package acl

import "net/netip"

// AllowsRemote checks whether any non-local unicast source can pass the
// ordered rules on bind. Private networks may be routed or forwarded. An
// unspecified IPv6 address or an unresolved name can accept either family.
func (l *List) AllowsRemote(bind netip.Addr) bool {
	if l == nil || len(l.rules) == 0 {
		return true
	}
	bind = bind.Unmap()
	blocked := make(deniedPrefixes)
	for _, cidr := range []string{
		"0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/3",
		"::/127", "::ffff:0:0/96", "fe80::/10", "ff00::/8",
	} {
		p, _ := netip.ParsePrefix(cidr)
		blocked.add(p)
	}
	for _, r := range l.rules {
		p := normalise(r.prefix)
		if bind.Is4() && p.Addr().Is6() || bind.Is6() && !bind.IsUnspecified() && p.Addr().Is4() {
			continue
		}
		if !r.allow {
			blocked.add(p)
		} else if !blocked.covers(p) {
			return true
		}
	}
	return false
}

// A rule can be shadowed by several smaller prefixes. Coalesce siblings as
// they arrive, so a lookup visits at most one ancestor per address bit.
type deniedPrefixes map[netip.Prefix]struct{}

func (d deniedPrefixes) add(p netip.Prefix) {
	for p.Bits() > 0 {
		bit := p.Bits() - 1
		buf := p.Addr().AsSlice()
		buf[bit/8] ^= 0x80 >> (bit % 8)
		addr, _ := netip.AddrFromSlice(buf)
		sibling := netip.PrefixFrom(addr, p.Bits())
		if _, found := d[sibling]; !found {
			break
		}
		delete(d, sibling)
		p = netip.PrefixFrom(p.Addr(), bit).Masked()
	}
	d[p] = struct{}{}
}

func (d deniedPrefixes) covers(p netip.Prefix) bool {
	for bits := p.Bits(); bits >= 0; bits-- {
		parent := netip.PrefixFrom(p.Addr(), bits).Masked()
		if _, found := d[parent]; found {
			return true
		}
	}
	return false
}
