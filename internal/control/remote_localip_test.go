package control

import (
	"net"
	"net/netip"
	"testing"
)

// TestIsPrivateIPv4 pins the RFC1918 ranges the Host picker prefers: a home
// or office LAN address, not a public one and not the loopback.
func TestIsPrivateIPv4(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"192.168.1.10", true},
		{"10.0.0.5", true},
		{"172.16.0.1", true},
		{"172.31.255.1", true},
		{"172.32.0.1", false},
		{"172.15.0.1", false},
		{"8.8.8.8", false},
		{"127.0.0.1", false},
	}
	for _, c := range cases {
		if got := isPrivateIPv4(net.ParseIP(c.ip)); got != c.want {
			t.Errorf("isPrivateIPv4(%s) = %v, want %v", c.ip, got, c.want)
		}
	}
}

// TestDetectLocalIPReturnsSaneAddress checks the detection never hands back
// garbage: either nothing (the picker then offers only 0.0.0.0) or a real,
// non-loopback address.
func TestDetectLocalIPReturnsSaneAddress(t *testing.T) {
	got := detectLocalIP()
	if got == "" {
		return
	}
	ip, err := netip.ParseAddr(got)
	if err != nil {
		t.Fatalf("detectLocalIP returned %q, which is not an address: %v", got, err)
	}
	if ip.IsLoopback() {
		t.Errorf("detectLocalIP returned the loopback %q", got)
	}
}
