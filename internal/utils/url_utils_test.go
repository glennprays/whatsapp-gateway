package utils

import (
	"net"
	"strings"
	"testing"

	"github.com/glennprays/whatsapp-gateway/pkg/netpolicy"
)

func TestIsPrivateIP(t *testing.T) {
	tests := []struct {
		name    string
		ip      string
		private bool
	}{
		{"loopback", "127.0.0.1", true},
		{"loopback high", "127.255.255.255", true},
		{"10.x", "10.0.0.1", true},
		{"172.16.x", "172.16.0.1", true},
		{"192.168.x", "192.168.1.1", true},
		{"link-local", "169.254.1.1", true},
		{"zero network", "0.0.0.1", true},
		{"public 8.8.8.8", "8.8.8.8", false},
		{"public 1.1.1.1", "1.1.1.1", false},
		{"public 93.184.216.34", "93.184.216.34", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := net.ParseIP(tt.ip)
			if ip == nil {
				t.Fatalf("failed to parse IP: %s", tt.ip)
			}
			got := IsPrivateIP(ip)
			if got != tt.private {
				t.Errorf("IsPrivateIP(%s) = %v, want %v", tt.ip, got, tt.private)
			}
		})
	}
}

func TestValidateURL_Schemes(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"ftp blocked", "ftp://example.com/file", true},
		{"javascript blocked", "javascript:alert(1)", true},
		{"file blocked", "file:///etc/passwd", true},
		{"empty string", "", true},
		{"no scheme", "example.com", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateURL(tt.url)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateURL(%q) error = %v, wantErr %v", tt.url, err, tt.wantErr)
			}
		})
	}
}

func TestValidateURL_PublicHTTPS(t *testing.T) {
	// A well-known public domain should pass.
	// Note: this test requires DNS resolution, so it may fail in fully offline environments.
	err := ValidateURL("https://example.com/webhook")
	if err != nil {
		t.Errorf("expected public HTTPS URL to pass, got: %v", err)
	}
}

func TestValidateURL_PrivateHosts(t *testing.T) {
	// These use IP literals so DNS resolution returns the IP directly.
	tests := []struct {
		name string
		url  string
	}{
		{"loopback", "http://127.0.0.1/hook"},
		{"private 10.x", "http://10.0.0.1/hook"},
		{"private 192.168.x", "http://192.168.1.1/hook"},
		{"link-local", "http://169.254.169.254/latest/meta-data/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateURL(tt.url)
			if err == nil {
				t.Errorf("expected ValidateURL(%q) to block private IP, but it passed", tt.url)
			}
		})
	}
}

func TestValidateURLWithPolicy(t *testing.T) {
	mustParse := func(raw string) *netpolicy.Policy {
		p, err := netpolicy.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name    string
		url     string
		policy  *netpolicy.Policy
		blocked bool
	}{
		{"private literal blocked without policy", "http://10.20.1.5/hook", nil, true},
		{"private literal allowed by CIDR", "http://10.20.1.5/hook", mustParse("10.20.0.0/16"), false},
		{"private literal outside CIDR", "http://10.21.1.5/hook", mustParse("10.20.0.0/16"), true},
		{"allowlisted hostname", "http://localhost:8080/hook", mustParse("localhost"), false},
		{"near-miss hostname", "http://localhost.evil.invalid/hook", mustParse("localhost"), true},
		{"loopback IP entry", "http://127.0.0.1/hook", mustParse("127.0.0.1"), false},
		{"link-local blocked under 10/8", "http://169.254.169.254/", mustParse("10.0.0.0/8"), true},
		{"link-local blocked under nil", "http://169.254.169.254/", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateURLWithPolicy(tc.url, tc.policy)
			if tc.blocked && err == nil {
				t.Fatal("expected block, got nil")
			}
			if !tc.blocked && err != nil {
				t.Fatalf("expected allow, got %v", err)
			}
			if tc.blocked && strings.Contains(tc.url, "169.254") && !strings.Contains(err.Error(), "blocked SSRF target") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
