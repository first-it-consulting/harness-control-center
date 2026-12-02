package control

// The remote listener: the one place the Control Center stops being
// loopback-only (ADR-0024). Off unless an address is configured, TLS
// only, reachable by paired devices with tokens, never by the link-token
// login. This file holds its configuration and validation; the listener
// and handlers live in remote_serve.go.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// MaxDevices bounds the paired devices; MaxRemoteHosts the names the
// listener answers to.
const (
	MaxDevices     = 20
	MaxRemoteHosts = 16
)

// Remote is the "Reach from other devices" block of the config.
type Remote struct {
	// Listen is the address and port the remote listener binds, empty
	// when remote access is off.
	Listen string `yaml:"listen,omitempty" json:"listen,omitempty"`
	// Hosts are the host names the listener answers to (the Host header
	// must be one of them), the listen IP included.
	Hosts []string `yaml:"hosts,omitempty" json:"hosts,omitempty"`
	// CertFile and KeyFile are the user's own TLS material. Without
	// them the Control Center makes and reuses its own CA and server
	// certificate in its config dir.
	CertFile string   `yaml:"certFile,omitempty" json:"certFile,omitempty"`
	KeyFile  string   `yaml:"keyFile,omitempty" json:"keyFile,omitempty"`
	Devices  []Device `yaml:"devices,omitempty" json:"devices,omitempty"`
}

// Device is one paired device. The token itself is never stored: only
// its SHA-256, so a read config file cannot be used to impersonate.
type Device struct {
	Name      string    `yaml:"name" json:"name"`
	TokenHash string    `yaml:"tokenHash" json:"-"`
	Created   time.Time `yaml:"created" json:"created"`
	LastSeen  time.Time `yaml:"lastSeen,omitempty" json:"-"`
	LastIP    string    `yaml:"lastIP,omitempty" json:"lastIP,omitempty"`
}

// MarshalJSON hides the token hash even from callers that forgot to, and
// a device that has never been seen says so by leaving lastSeen out.
func (d Device) MarshalJSON() ([]byte, error) {
	type public struct {
		Name     string     `json:"name"`
		Created  time.Time  `json:"created"`
		LastSeen *time.Time `json:"lastSeen,omitempty"`
		LastIP   string     `json:"lastIP,omitempty"`
	}
	p := public{Name: d.Name, Created: d.Created, LastIP: d.LastIP}
	if !d.LastSeen.IsZero() {
		p.LastSeen = &d.LastSeen
	}
	return json.Marshal(p)
}

// hashToken is how a device token is kept: SHA-256, hex.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// remoteHostRe is a lower-case DNS name: labels of letters, digits and
// dashes. IPs are accepted separately.
var remoteHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// Validate checks the block; the zero value (off) is always valid.
func (r Remote) Validate() error {
	if r.Listen != "" {
		if _, err := netip.ParseAddrPort(r.Listen); err != nil {
			return fmt.Errorf("remote listen %q must be an IP and port, e.g. 192.168.1.10:7443", r.Listen)
		}
		if len(r.Hosts) == 0 {
			return fmt.Errorf("remote access needs at least one name the listener answers to")
		}
		if len(r.Hosts) > MaxRemoteHosts {
			return fmt.Errorf("at most %d remote host names", MaxRemoteHosts)
		}
		for _, h := range r.Hosts {
			if _, err := netip.ParseAddr(h); err == nil {
				continue // an IP, IPv6 included: colons are part of it
			}
			if strings.Contains(h, ":") {
				return fmt.Errorf("remote host %q must be a name or IP without a port", h)
			}
			if h != strings.ToLower(h) {
				return fmt.Errorf("remote host %q must be lowercase", h)
			}
			if !remoteHostRe.MatchString(h) {
				return fmt.Errorf("remote host %q is neither an IP nor a lowercase name", h)
			}
		}
		if (r.CertFile == "") != (r.KeyFile == "") {
			return fmt.Errorf("remote certificate needs both certFile and keyFile, or neither")
		}
	}
	if len(r.Devices) > MaxDevices {
		return fmt.Errorf("at most %d paired devices", MaxDevices)
	}
	seen := map[string]bool{}
	for _, d := range r.Devices {
		if d.Name == "" || len(d.Name) > 40 || strings.ContainsFunc(d.Name, unicode.IsControl) {
			return fmt.Errorf("device name %q must be 1-40 characters without control characters", d.Name)
		}
		if seen[d.Name] {
			return fmt.Errorf("device %s is listed twice", d.Name)
		}
		seen[d.Name] = true
		if b, err := hex.DecodeString(d.TokenHash); err != nil || len(b) != sha256.Size {
			return fmt.Errorf("device %s: token hash must be %d hex digits", d.Name, sha256.Size*2)
		}
	}
	return nil
}
