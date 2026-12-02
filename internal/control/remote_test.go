package control

import (
	"runtime"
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
		{"hosts needed", Remote{Listen: "192.168.1.10:7443"}, "at least one name"},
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
