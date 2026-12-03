package control

import (
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The remote listener's configuration: off unless an address is set, and
// then every part of it checked, because this is the one place the
// Control Center stops being loopback-only.

func TestRemoteValidate(t *testing.T) {
	cases := []struct {
		name string
		r    Remote
		want string
	}{
		{"off", Remote{}, ""},
		{"good", Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa", "192.168.1.10"}}, ""},
		{"listen not ip:port", Remote{Listen: "hcc:7443"}, "IP and port"},
		{"listen no port", Remote{Listen: "192.168.1.10"}, "IP and port"},
		{"no hosts is fine", Remote{Listen: "192.168.1.10:7443"}, ""},
		{"wildcard listen", Remote{Listen: "0.0.0.0:7443", Hosts: []string{"hcc.home.arpa"}}, ""},
		{"host with port", Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa:7443"}}, "without a port"},
		{"host uppercase", Remote{Listen: "192.168.1.10:7443", Hosts: []string{"HCC.Home.Arpa"}}, "lowercase"},
		{"too many hosts", Remote{Listen: "192.168.1.10:7443", Hosts: hostsN(17)}, "at most"},
		{"cert without key", Remote{Listen: "192.168.1.10:7443", Hosts: []string{"a"}, CertFile: "/x/c.pem"}, "both"},
		{"key without cert", Remote{Listen: "192.168.1.10:7443", Hosts: []string{"a"}, KeyFile: "/x/c.key"}, "both"},
	}
	for _, tc := range cases {
		err := tc.r.Validate()
		if tc.want == "" && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: error %v, want it to say %q", tc.name, err, tc.want)
		}
	}
}

func hostsN(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "h" + strings.Repeat("a", i%10+1) + ".lan"
	}
	return out
}

func TestRemoteDevicesValidate(t *testing.T) {
	r := Remote{Listen: "10.8.0.5:7443", Hosts: []string{"10.8.0.5"}}
	for i := 0; i < MaxDevices; i++ {
		r.Devices = append(r.Devices, Device{
			Name:      "phone-" + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			TokenHash: strings.Repeat("ab", 32),
			Created:   time.Now(),
		})
	}
	if err := r.Validate(); err != nil {
		t.Errorf("%d devices: %v", MaxDevices, err)
	}
	r.Devices = append(r.Devices, Device{Name: "one too many", TokenHash: strings.Repeat("cd", 32)})
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("the %dth device: %v", MaxDevices+1, err)
	}
	bad := []struct{ name, hash, want string }{
		{"", strings.Repeat("ab", 32), "name"},
		{"bad\x00name", strings.Repeat("ab", 32), "name"},
		{"phone", "nothex", "token hash"},
		{"phone", strings.Repeat("ab", 31), "token hash"},
	}
	for _, b := range bad {
		r := Remote{Listen: "10.8.0.5:7443", Hosts: []string{"10.8.0.5"},
			Devices: []Device{{Name: b.name, TokenHash: b.hash}}}
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("device %q hash %q: error %v, want it to say %q", b.name, b.hash, err, b.want)
		}
	}
}

// The remote block rides in the config file like everything else:
// unknown fields are errors, and it survives a save unchanged.
func TestRemoteConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/control.yaml"
	local := RunnerRef{Name: "local", SSH: "hcc-local"}
	if runtime.GOOS != "windows" { // runners are Unix; from Windows they are reached over ssh
		local = RunnerRef{Name: "local", Socket: "/run/hcc/runner.sock"}
	}
	c := &Config{Runners: []RunnerRef{local},
		Remote: Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa", "192.168.1.10"},
			CertFile: "/x/c.pem", KeyFile: "/x/c.key"}}
	if err := SaveConfig(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Remote.Listen != c.Remote.Listen || strings.Join(got.Remote.Hosts, ",") != "hcc.home.arpa,192.168.1.10" ||
		got.Remote.CertFile != "/x/c.pem" || got.Remote.KeyFile != "/x/c.key" {
		t.Errorf("round trip lost the remote block: %+v", got.Remote)
	}
	// A token hash written with the devices never comes back as JSON.
	d := Device{Name: "phone", TokenHash: strings.Repeat("ef", 32), Created: time.Now()}
	j, err := d.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(j), "efef") {
		t.Errorf("the token hash leaked into JSON: %s", j)
	}
}

func TestEffectiveHosts(t *testing.T) {
	// The listen address and this machine's <hostname>.local are always
	// in; typed names stay; duplicates go.
	r := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa", "192.168.1.10"}}
	got, err := effectiveHosts(r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "hcc.home.arpa") {
		t.Errorf("a typed name vanished: %v", got)
	}
	if !slices.Contains(got, "192.168.1.10") {
		t.Errorf("the listen address is missing: %v", got)
	}
	for _, n := range localNames() {
		if !slices.Contains(got, n) {
			t.Errorf("%s is missing: %v", n, got)
		}
	}
	if slices.Contains(got, "") {
		t.Errorf("an empty name answers to nothing: %v", got)
	}
	// Empty hosts: the address and the local name are enough.
	got, err = effectiveHosts(Remote{Listen: "10.8.0.5:7443"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "10.8.0.5") {
		t.Errorf("the address alone should answer: %v", got)
	}
	// A wildcard address has no name of its own and is refused.
	if _, err := effectiveHosts(Remote{Listen: "0.0.0.0:7443"}); err == nil {
		t.Error("0.0.0.0 was accepted as a name source")
	}
	if _, err := effectiveHosts(Remote{Listen: "[::]:7443"}); err == nil {
		t.Error(":: was accepted as a name source")
	}
	// The cap counts the effective set, so typed names cannot reach the
	// limit and the automatic names push past it unnoticed.
	if _, err := effectiveHostsWith(Remote{Listen: "10.8.0.5:7443", Hosts: hostsN(MaxRemoteHosts)},
		func() []string { return []string{"mac.local"} }); err == nil {
		t.Error("MaxRemoteHosts counted only the typed names")
	}
	// Right at the limit still works: the 16 typed names already include
	// the listen address, and the machine adds no name here.
	h16 := hostsN(MaxRemoteHosts)
	h16[0] = "10.8.0.5"
	if _, err := effectiveHostsWith(Remote{Listen: "10.8.0.5:7443", Hosts: h16},
		func() []string { return nil }); err != nil {
		t.Errorf("the limit itself was refused: %v", err)
	}
}

func TestLocalNames(t *testing.T) {
	// Whatever this machine is called, every name it yields must be a
	// usable lowercase DNS name; a bare host name carries the Bonjour
	// suffix, a fully qualified one stands as it is.
	for _, n := range localNames() {
		if !remoteHostRe.MatchString(n) {
			t.Errorf("local name %q is not a lowercase DNS name", n)
		}
		if !strings.Contains(strings.TrimSuffix(n, ".local"), ".") && !strings.HasSuffix(n, ".local") {
			t.Errorf("bare name %q has no .local suffix", n)
		}
	}
}

func TestLocalNamesFrom(t *testing.T) {
	cases := map[string][]string{
		"Helges-MacBook-Pro":           {"helges-macbook-pro.local"},
		"helges-macbook-pro.":          {"helges-macbook-pro.local"},
		"helges-macbook-pro.fritz.box": {"helges-macbook-pro.fritz.box"}, // already fully qualified
		"helges-macbook-pro.local":     {"helges-macbook-pro.local"},     // already a Bonjour name
		"":                             nil,
		"-bad":                         nil,
		"h cc":                         nil,
		"host..broken":                 nil,
	}
	for in, want := range cases {
		got := localNamesFrom(in)
		if len(got) != len(want) {
			t.Errorf("localNamesFrom(%q) = %v, want %v", in, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("localNamesFrom(%q) = %v, want %v", in, got, want)
				break
			}
		}
	}
}

// The machine's names are added to what the user typed, with the
// injectable hostname standing in for this machine.
func TestEffectiveHostsWithNames(t *testing.T) {
	r := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa"}}
	got, err := effectiveHostsWith(r, func() []string { return []string{"mac.fritz.box", "mac.local"} })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"hcc.home.arpa", "192.168.1.10", "mac.fritz.box", "mac.local"}
	if !slices.Equal(got, want) {
		t.Errorf("effectiveHostsWith = %v, want %v", got, want)
	}
	// No duplicates when the user typed a machine name themselves.
	r.Hosts = []string{"mac.local"}
	got, _ = effectiveHostsWith(r, func() []string { return []string{"mac.local"} })
	n := 0
	for _, h := range got {
		if h == "mac.local" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("a machine name typed and added appears %d times: %v", n, got)
	}
}
