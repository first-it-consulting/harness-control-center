package control

// The remote listener: the one place the Control Center stops being
// loopback-only (ADR-0024). Off unless an address is configured, TLS
// only, reachable by paired devices with tokens, never by the link-token
// login. This file holds its configuration and validation; the listener
// and handlers live in remote_serve.go.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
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
	CertFile string `yaml:"certFile,omitempty" json:"certFile,omitempty"`
	KeyFile  string `yaml:"keyFile,omitempty" json:"keyFile,omitempty"`
	// Off stops the listener while the address stays configured, so
	// turning remote access back on does not have to be typed again: the
	// switch turns the listener, not the address. The zero value (false)
	// is "not off", so a config that only sets Listen still runs.
	Off     bool     `yaml:"off,omitempty" json:"off,omitempty"`
	Devices []Device `yaml:"devices,omitempty" json:"devices,omitempty"`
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

// Validate checks the block; the zero value (off) is always valid. An
// empty Hosts is allowed: the listener always answers to its own listen
// address and this machine's <hostname>.local (see effectiveHosts), so
// there is nothing a person has to type to start.
func (r Remote) Validate() error {
	if r.Listen != "" {
		if _, err := netip.ParseAddrPort(r.Listen); err != nil {
			return fmt.Errorf("remote listen %q must be an IP and port, e.g. 192.168.1.10:7443", r.Listen)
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

// effectiveHosts is what the listener answers to and what the self-made
// certificate names: the configured names, the listen address itself,
// and this machine's own names (localNames). None of the last two are
// the user's to type: their phone reaches this Mac by its address or by
// its own name without knowing any name, and a name they did not enter
// is still theirs - the machine's own. A listen address that is every
// address (0.0.0.0, ::) answers to no name of its own and gets no
// error-free list: remoteApply refuses it for the self-made certificate
// (the certificate would have to name every address this machine might
// ever have) and keeps the typed names with the user's own certificate.
func effectiveHosts(r Remote) ([]string, error) {
	return effectiveHostsWith(r, localNames)
}

// effectiveHostsWith is effectiveHosts with the machine's names coming
// from a function a test (or macOS) can replace.
func effectiveHostsWith(r Remote, names func() []string) ([]string, error) {
	ap, err := netip.ParseAddrPort(r.Listen)
	if err != nil {
		return nil, fmt.Errorf("remote listen %q must be an IP and port", r.Listen)
	}
	if ap.Addr().IsUnspecified() {
		return nil, fmt.Errorf("remote listen %q is every address on this machine; name the address your devices reach you on, e.g. 192.168.1.10:7443", r.Listen)
	}
	hosts := append([]string(nil), r.Hosts...)
	if ip := ap.Addr().String(); !slices.Contains(hosts, ip) {
		hosts = append(hosts, ip)
	}
	for _, n := range names() {
		if !slices.Contains(hosts, n) {
			hosts = append(hosts, n)
		}
	}
	// The cap counts what actually answers, not just what was typed.
	if len(hosts) > MaxRemoteHosts {
		return nil, fmt.Errorf("at most %d remote host names in all, counting the address and this machine's own", MaxRemoteHosts)
	}
	return hosts, nil
}

// localNames is this machine's own name, which every device on the
// network already knows one way or another: a bare host name becomes
// <name>.local (Bonjour), a fully qualified one (a DHCP or
// search-suffix name like host.fritz.box) is reachable by that name
// already and is named as it is - appending ".local" to it would invent
// a name that resolves nowhere. Every label must be a usable DNS label,
// or the name is left out. On macOS the Bonjour name from scutil is the
// one mDNSD actually answers to (the system hostname may carry a
// ".local" nobody registered); that lookup is localNamesOnMac, and any
// failure of it degrades to the plain rule.
func localNames() []string {
	h, err := hostname()
	if err != nil {
		return nil
	}
	return localNamesFrom(h)
}

// localIP is this machine's own address on the local network - the one a
// phone would reach it on - for the remote form's Host picker to default to.
// "" when the machine has no usable address, and the picker then offers only
// 0.0.0.0. A variable so a test can name this machine anything.
var localIP = detectLocalIP

// detectLocalIP is the first non-loopback IPv4 of an up interface, private
// ranges first: the address a device on the LAN uses, not a tunnel or a
// container bridge that happens to be listed first.
func detectLocalIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var first string
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ip, ok := addrIP(a)
			if !ok || ip.To4() == nil || ip.IsLoopback() {
				continue
			}
			if isPrivateIPv4(ip) {
				return ip.String()
			}
			if first == "" {
				first = ip.String()
			}
		}
	}
	return first
}

func addrIP(a net.Addr) (net.IP, bool) {
	switch v := a.(type) {
	case *net.IPNet:
		return v.IP, true
	case *net.IPAddr:
		return v.IP, true
	}
	return nil, false
}

// isPrivateIPv4 is the RFC1918 range a home or office LAN uses.
func isPrivateIPv4(ip net.IP) bool {
	four := ip.To4()
	if four == nil {
		return false
	}
	switch {
	case four[0] == 10:
		return true
	case four[0] == 172 && four[1] >= 16 && four[1] <= 31:
		return true
	case four[0] == 192 && four[1] == 168:
		return true
	}
	return false
}

// hostname is a variable so a test can name this machine anything.
var hostname = os.Hostname

func localNamesFrom(h string) []string {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "" || !remoteHostRe.MatchString(h) {
		return nil
	}
	if strings.Contains(h, ".") {
		return []string{h}
	}
	return []string{h + ".local"}
}

// localNamesOnMac is localNames plus the Bonjour name scutil knows
// about, when scutil is there and answers.
func localNamesOnMac() []string {
	out := localNames()
	if runtime.GOOS != "darwin" {
		return out
	}
	if n := bonjourName(); n != "" && !slices.Contains(out, n) {
		out = append(out, n)
	}
	return out
}

// bonjourName asks the macOS directory for the LocalHostName (the name
// mDNSD advertises, already without a suffix); "" for any failure - a
// missing binary, a machine with no Bonjour name, a timeout.
func bonjourName() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "scutil", "--get", "LocalHostName").Output()
	if err != nil {
		return ""
	}
	n := strings.ToLower(strings.TrimSpace(string(out)))
	if n == "" || !remoteHostRe.MatchString(n) {
		return ""
	}
	return n + ".local"
}
