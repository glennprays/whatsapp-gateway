// Package netpolicy holds the operator allowlist for private webhook targets
// (WEBHOOK_PRIVATE_ALLOWLIST). A nil *Policy allows nothing extra.
package netpolicy

import (
	"fmt"
	"net"
	"regexp"
	"strings"
)

// Policy is a parsed allowlist: exact hostnames and IP ranges.
type Policy struct {
	hosts   map[string]struct{}
	nets    []*net.IPNet
	entries []string
}

var hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

var linkLocalNets = []*net.IPNet{
	mustCIDR("169.254.0.0/16"),
	mustCIDR("fe80::/10"),
}

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// Parse reads a comma-separated list of hostnames, CIDRs and IP literals.
// It returns nil, nil when the list has no entries. An entry that does not
// parse, or a range overlapping link-local (169.254.0.0/16, fe80::/10, where
// cloud metadata services live), is an error; 0.0.0.0/0 is one.
func Parse(raw string) (*Policy, error) {
	p := &Policy{hosts: map[string]struct{}{}}
	for _, e := range strings.Split(raw, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		var n *net.IPNet
		switch {
		case strings.Contains(e, "/"):
			_, cidr, err := net.ParseCIDR(e)
			if err != nil {
				return nil, fmt.Errorf("invalid WEBHOOK_PRIVATE_ALLOWLIST entry %q", e)
			}
			n = cidr
		case net.ParseIP(e) != nil:
			ip := net.ParseIP(e)
			bits := 128
			if v4 := ip.To4(); v4 != nil {
				ip, bits = v4, 32
			}
			n = &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}
		default:
			h := strings.TrimSuffix(strings.ToLower(e), ".")
			if !hostnameRe.MatchString(h) {
				return nil, fmt.Errorf("invalid WEBHOOK_PRIVATE_ALLOWLIST entry %q", e)
			}
			p.hosts[h] = struct{}{}
			p.entries = append(p.entries, e)
			continue
		}
		for _, ll := range linkLocalNets {
			if n.Contains(ll.IP) || ll.Contains(n.IP) {
				return nil, fmt.Errorf("WEBHOOK_PRIVATE_ALLOWLIST entry %q overlaps link-local range", e)
			}
		}
		p.nets = append(p.nets, n)
		p.entries = append(p.entries, e)
	}
	if len(p.entries) == 0 {
		return nil, nil
	}
	return p, nil
}

// AllowsHost reports whether host matches a hostname entry exactly
// (case-insensitive, one trailing dot ignored).
func (p *Policy) AllowsHost(host string) bool {
	if p == nil {
		return false
	}
	_, ok := p.hosts[strings.TrimSuffix(strings.ToLower(host), ".")]
	return ok
}

// AllowsIP reports whether ip lies inside a range or IP entry.
func (p *Policy) AllowsIP(ip net.IP) bool {
	if p == nil {
		return false
	}
	for _, n := range p.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Entries returns the entries as configured, in order.
func (p *Policy) Entries() []string {
	if p == nil {
		return nil
	}
	return p.entries
}

// IsLinkLocal reports whether ip is link-local unicast or multicast. These
// addresses are never allowed, whatever the policy says.
func IsLinkLocal(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}
