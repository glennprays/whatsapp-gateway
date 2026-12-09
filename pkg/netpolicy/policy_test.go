package netpolicy

import (
	"net"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	p, err := Parse(" parley , Host.Docker.Internal., 10.20.0.0/16,192.168.1.10, fd12:3456::/48 ,")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, h := range []string{"parley", "PARLEY", "host.docker.internal"} {
		if !p.AllowsHost(h) {
			t.Errorf("AllowsHost(%q) = false", h)
		}
	}
	if p.AllowsHost("parley.evil.example") {
		t.Error("near-miss hostname allowed")
	}
	for _, ip := range []string{"10.20.3.4", "192.168.1.10", "fd12:3456::1"} {
		if !p.AllowsIP(net.ParseIP(ip)) {
			t.Errorf("AllowsIP(%s) = false", ip)
		}
	}
	for _, ip := range []string{"10.21.0.1", "192.168.1.11"} {
		if p.AllowsIP(net.ParseIP(ip)) {
			t.Errorf("AllowsIP(%s) = true", ip)
		}
	}
	if got := len(p.Entries()); got != 5 {
		t.Fatalf("Entries = %d, want 5", got)
	}

	for _, empty := range []string{"", "  ", " , ,"} {
		p, err := Parse(empty)
		if err != nil || p != nil {
			t.Fatalf("Parse(%q) = %v, %v; want nil, nil", empty, p, err)
		}
	}

	rejected := map[string]string{
		"not a host!":      "invalid",
		"10.0.0.0/33":      "invalid",
		"-bad":             "invalid",
		"169.254.169.254":  "link-local",
		"169.254.0.0/16":   "link-local",
		"169.0.0.0/8":      "link-local",
		"fe80::/10":        "link-local",
		"fe80::1":          "link-local",
		"0.0.0.0/0":        "link-local",
		"parley,0.0.0.0/0": "link-local",
	}
	for in, kind := range rejected {
		_, err := Parse(in)
		if err == nil {
			t.Errorf("Parse(%q) accepted, want %s error", in, kind)
			continue
		}
		if kind == "link-local" && !strings.Contains(err.Error(), "overlaps link-local range") {
			t.Errorf("Parse(%q) err = %v, want link-local overlap", in, err)
		}
	}
}

func TestNilPolicyAllowsNothing(t *testing.T) {
	var p *Policy
	if p.AllowsHost("localhost") || p.AllowsIP(net.ParseIP("127.0.0.1")) || p.Entries() != nil {
		t.Fatal("nil policy must allow nothing")
	}
}

func TestIsLinkLocal(t *testing.T) {
	for _, ip := range []string{"169.254.169.254", "fe80::1", "::ffff:169.254.1.1"} {
		if !IsLinkLocal(net.ParseIP(ip)) {
			t.Errorf("IsLinkLocal(%s) = false", ip)
		}
	}
	for _, ip := range []string{"10.0.0.1", "127.0.0.1", "8.8.8.8"} {
		if IsLinkLocal(net.ParseIP(ip)) {
			t.Errorf("IsLinkLocal(%s) = true", ip)
		}
	}
}
