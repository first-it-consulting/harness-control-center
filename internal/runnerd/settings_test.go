package runnerd

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
)

// commentedConfig is goodConfig with comments and settings to keep. The
// deny list has a file of its own, so it is named here, next to the
// configuration: a test must never write to /etc/hcc.
func commentedConfig(dir string) string {
	return `# Managed by install-runner.sh.
` + "target: server:hcc-dev\n" + `# How many jobs at once.
maxConcurrent: 2 # keep me
runnerUser: hcc-runner
socket: /run/hcc/runner.sock
socketGroup: hcc
stateDir: /var/lib/hcc/state
toolsDenyFile: ` + filepath.Join(dir, "tools-deny") + `
firecracker:
  helper: /usr/local/lib/hcc/hcc-helper
  jailer: /usr/local/lib/hcc/jailer
  firecracker: /usr/local/lib/hcc/firecracker
  chrootBase: /var/lib/hcc-jails
  stagingDir: /var/lib/hcc/staging
  imageRoot: /var/lib/hcc/images
  uid: 64000
  gid: 64000
images:
  base:
    kernel: /var/lib/hcc/images/base/vmlinux
    rootfs: /var/lib/hcc/images/base/rootfs.ext4
retention:
  maxJobs: 50
pricing:
  old-model: {input: 1, output: 2}
`
}

// writeSettingsConfig writes commentedConfig and returns the configuration
// and the deny list file beside it.
func writeSettingsConfig(t *testing.T) (path, denyFile string) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(dir, "runner.yaml")
	if err := os.WriteFile(path, []byte(commentedConfig(dir)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, filepath.Join(dir, "tools-deny")
}

var wide = SettingsBounds{MaxConcurrent: 8, MaxPluginVMs: 8, MaxDiskMiB: 16384}

func loadSettings(t *testing.T, path string) Settings {
	t.Helper()
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Settings()
}

func TestApplySettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	path, _ := writeSettingsConfig(t)
	s := loadSettings(t, path)
	if s.MaxConcurrent != 2 || s.RetentionJobs != 50 || s.RetentionAge != DefaultRetentionAge.String() || s.Pricing["old-model"].OutputPerMTok != 2 {
		t.Fatalf("settings = %+v", s)
	}
	s.MaxConcurrent, s.MaxPluginVMs, s.MaxDiskMiB = 4, 1, 4096
	s.RetentionJobs, s.RetentionAge = 200, "168h0m0s"
	s.ApprovalTimeout, s.MinScheduleInterval, s.ContactTimeout = "10m", "1h", "24h"
	s.Pricing = map[string]budget.Price{"claude-opus-5-5": {InputPerMTok: 15, OutputPerMTok: 75.5}}
	if err := ApplySettings(path, s, wide); err != nil {
		t.Fatal(err)
	}
	got := loadSettings(t, path)
	if got.MaxConcurrent != 4 || got.MaxPluginVMs != 1 || got.MaxDiskMiB != 4096 || got.RetentionJobs != 200 ||
		got.RetentionAge != "168h0m0s" || got.ApprovalTimeout != "10m" || got.MinScheduleInterval != "1h" ||
		got.ContactTimeout != "24h" || len(got.Pricing) != 1 || got.Pricing["claude-opus-5-5"].OutputPerMTok != 75.5 {
		t.Errorf("after apply: %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"# Managed by install-runner.sh.", "# How many jobs at once.", "# keep me", "chrootBase: /var/lib/hcc-jails"} {
		if !strings.Contains(string(data), keep) {
			t.Errorf("lost %q:\n%s", keep, data)
		}
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", fi.Mode(), err)
	}

	// No prices: the table goes.
	got.Pricing = nil
	if err := ApplySettings(path, got, wide); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "pricing") {
		t.Errorf("pricing kept:\n%s", data)
	}
}

// TestApplyPricingReplaces is the file side of ADR-0030: a pushed table
// replaces the prices the file held and keeps everything else (and its
// comments); an empty table takes the prices away; a table the bounds
// refuse is refused with the file left alone.
func TestApplyPricingReplaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	path, _ := writeSettingsConfig(t)
	table := map[string]budget.Price{"new-model": {InputPerMTok: 3, OutputPerMTok: 15}, "free-model": {}}
	if err := ApplyPricing(path, table); err != nil {
		t.Fatal(err)
	}
	got := loadSettings(t, path)
	if len(got.Pricing) != 2 || got.Pricing["new-model"] != table["new-model"] || got.Pricing["free-model"] != (budget.Price{}) {
		t.Fatalf("after the push: %+v", got.Pricing)
	}
	if _, ok := got.Pricing["old-model"]; ok {
		t.Error("the price the file held survived the push")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# keep me") || !strings.Contains(string(data), "chrootBase:") {
		t.Errorf("the file's own words did not survive the push:\n%s", data)
	}
	if err := ApplyPricing(path, nil); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "pricing") {
		t.Errorf("an empty table kept the prices:\n%s", data)
	}
	if err := ApplyPricing(path, map[string]budget.Price{"a model\n": {}}); err == nil {
		t.Error("an invalid model name was accepted")
	}
	if err := ApplyPricing(path, map[string]budget.Price{"m": {InputPerMTok: -1}}); err == nil {
		t.Error("a negative price was accepted")
	}
	many := map[string]budget.Price{}
	for i := range MaxPricedModels + 1 {
		many["m"+strconv.Itoa(i)] = budget.Price{}
	}
	if err := ApplyPricing(path, many); err == nil {
		t.Error("a table over the bound was accepted")
	}
	if after, _ := os.ReadFile(path); string(after) != string(data) {
		t.Error("a refused table wrote the file")
	}
}

// TestApplySettingsToolsDeny pins the deny list's own file: it is set, it
// comes back as it was set, an empty list empties it, and a name that is
// not a package name is refused with the file left alone.
func TestApplySettingsToolsDeny(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	path, denyFile := writeSettingsConfig(t)
	base := loadSettings(t, path)
	if len(base.ToolsDeny) != 0 {
		t.Fatalf("a fresh host refuses %v", base.ToolsDeny)
	}

	// Set: out of order and twice, so the stored list is sorted and deduped.
	s := base
	s.ToolsDeny = []string{"jq", "curl", "jq@1.8.2-r0", "python3"}
	if err := ApplySettings(path, s, wide); err != nil {
		t.Fatal(err)
	}
	if got := loadSettings(t, path).ToolsDeny; !slices.Equal(got, []string{"curl", "jq", "python3"}) {
		t.Errorf("ToolsDeny = %v", got)
	}
	data, err := os.ReadFile(denyFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "curl\njq\npython3\n" {
		t.Errorf("deny file = %q", data)
	}
	if fi, err := os.Stat(denyFile); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("deny file mode = %v, %v", fi.Mode(), err)
	}
	// The deny list is not a runner.yaml setting: the file keeps its own
	// shape, and the configuration is not polluted with it.
	if cfg, _ := os.ReadFile(path); strings.Contains(string(cfg), "jq") {
		t.Errorf("the deny list went into runner.yaml:\n%s", cfg)
	}

	// Clear: an empty list empties the file, and the file is still there.
	s.ToolsDeny = nil
	if err := ApplySettings(path, s, wide); err != nil {
		t.Fatal(err)
	}
	if got := loadSettings(t, path).ToolsDeny; len(got) != 0 {
		t.Errorf("after clearing: %v", got)
	}
	if data, err := os.ReadFile(denyFile); err != nil || len(data) != 0 {
		t.Errorf("deny file after clearing = %q, %v", data, err)
	}

	// Refused: the file is left exactly as it was.
	for name, list := range map[string][]string{
		"not a package name":  {"a tool"},
		"an empty name":       {""},
		"a path":              {"../../etc/passwd"},
		"an uppercase name":   {"JQ"},
		"a shell metachar":    {"jq; rm -rf /"},
		"one name too many":   append(pkgNames(MaxDeniedTools), "jq"),
		"a name over the cap": {strings.Repeat("a", 129)},
	} {
		s := base
		s.ToolsDeny = list
		if err := ApplySettings(path, s, wide); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if data, err := os.ReadFile(denyFile); err != nil || len(data) != 0 {
		t.Errorf("a refused change wrote the deny file: %q, %v", data, err)
	}

	// Exactly at the cap is fine, and the list is what comes back.
	atCap := base
	atCap.ToolsDeny = pkgNames(MaxDeniedTools)
	if err := ApplySettings(path, atCap, wide); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
	if got := loadSettings(t, path).ToolsDeny; len(got) != MaxDeniedTools {
		t.Errorf("at the cap: %d names", len(got))
	}
}

// TestSettingsDenyListReadsWhatTheRunnerDenies: the settings card must
// not claim an empty brake while the runner still applies one. A file the
// runner reads but this page cannot store back (an entry that is not a
// package name) is shown as the names the runner refuses, and saving it is
// refused, so the brake is never quietly dropped.
func TestSettingsDenyListReadsWhatTheRunnerDenies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	path, denyFile := writeSettingsConfig(t)
	// Written by hand, not by this page: a version is allowed here, and a
	// stray entry is not refused by the runner (it denies each word's name).
	broken := "jq@1.8.2-r0\npython3\njq; rm -rf /\n"
	if err := os.WriteFile(denyFile, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	got := loadSettings(t, path).ToolsDeny
	// What runner.denyList refuses: jq (whatever its version), python3, and
	// the words of the stray entry, each denied by its name.
	want := []string{"-rf", "/", "jq", "jq;", "python3", "rm"}
	if !slices.Equal(got, want) {
		t.Fatalf("ToolsDeny = %v, want %v", got, want)
	}

	s := loadSettings(t, path)
	s.ToolsDeny = got
	if err := ApplySettings(path, s, wide); err == nil {
		t.Error("saving a brake this page cannot store was accepted")
	}
	if data, err := os.ReadFile(denyFile); err != nil || string(data) != broken {
		t.Errorf("the denied change wrote the deny file: %q, %v", data, err)
	}

	// An entry the runner reads and the page can store is stored as it is.
	if err := os.WriteFile(denyFile, []byte("jq@1.8.2-r0\njq\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadSettings(t, path).ToolsDeny; !slices.Equal(got, []string{"jq"}) {
		t.Errorf("ToolsDeny = %v, want [jq]", got)
	}
}

// pkgNames returns n distinct package names.
func pkgNames(n int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, "pkg"+strconv.Itoa(i))
	}
	return out
}

// TestCheckDenyFile pins what the runner accepts in the deny list's file:
// it is a brake, so whoever can write it could lift one.
func TestCheckDenyFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes and owners")
	}
	dir := t.TempDir()
	// A file that is not there is an empty list, not an error.
	if err := checkDenyFile(filepath.Join(dir, "nope"), "nobody"); err != nil {
		t.Errorf("a missing file: %v", err)
	}
	good := filepath.Join(dir, "tools-deny")
	if err := os.WriteFile(good, []byte("jq\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkDenyFile(good, "nobody"); err != nil {
		t.Errorf("a plain file: %v", err)
	}
	for name, mode := range map[string]os.FileMode{
		"group writable": 0o664,
		"world writable": 0o606,
	} {
		if err := os.Chmod(good, mode); err != nil {
			t.Fatal(err)
		}
		if err := checkDenyFile(good, "nobody"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := os.Chmod(good, 0o644); err != nil { //nolint:gosec // the mode under test
		t.Fatal(err)
	}
	// A link is not the file: it could point at something else writes.
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if err := checkDenyFile(link, "nobody"); err == nil {
		t.Error("a symlink was accepted")
	}
	if err := checkDenyFile(dir, "nobody"); err == nil {
		t.Error("a directory was accepted")
	}
}

func TestApplySettingsRejectsAndKeepsTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	path, _ := writeSettingsConfig(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	base := loadSettings(t, path)
	for name, change := range map[string]func(*Settings){
		"above the host's bound": func(s *Settings) { s.MaxConcurrent = 9 },
		"no job at all":          func(s *Settings) { s.MaxConcurrent = 0 },
		"turning contact off":    func(s *Settings) { s.ContactTimeout = "off" },
		"approval too short":     func(s *Settings) { s.ApprovalTimeout = "5s" },
		"retention not a time":   func(s *Settings) { s.RetentionAge = "forever" },
		"disk too big":           func(s *Settings) { s.MaxDiskMiB = 1 << 30 },
		"negative price":         func(s *Settings) { s.Pricing = map[string]budget.Price{"m": {InputPerMTok: -1}} },
		"NaN price":              func(s *Settings) { s.Pricing = map[string]budget.Price{"m": {InputPerMTok: math.NaN()}} },
		"bad model name":         func(s *Settings) { s.Pricing = map[string]budget.Price{"a model\n": {}} },
	} {
		s := base
		change(&s)
		if err := ApplySettings(path, s, wide); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("file changed:\n%s", after)
	}
}

func TestSettingsCheck(t *testing.T) {
	cur := Settings{MaxConcurrent: 16, MaxPluginVMs: 2, MaxDiskMiB: 8192, ContactTimeout: "72h"}
	host := SettingsBounds{MaxConcurrent: 4, MaxPluginVMs: 4, MaxDiskMiB: 8192}
	// Above the bound but as configured: fine (the UI never widens).
	if err := cur.Check(cur, host); err != nil {
		t.Errorf("unchanged: %v", err)
	}
	s := cur
	s.MaxConcurrent = 17
	if err := s.Check(cur, host); err == nil {
		t.Error("widened past the bound")
	}
	s.MaxConcurrent = 3
	if err := s.Check(cur, host); err != nil {
		t.Errorf("lowered: %v", err)
	}
	s.ContactTimeout = "off"
	if err := s.Check(cur, host); err == nil {
		t.Error("contact timeout turned off from the UI")
	}
	if err := s.Check(cur, FileBounds()); err != nil {
		t.Errorf("restore with off: %v", err)
	}
	off := cur
	off.ContactTimeout = "off"
	if err := off.Check(off, host); err != nil {
		t.Errorf("off already: %v", err)
	}
	many := cur
	many.Pricing = map[string]budget.Price{}
	for i := range MaxPricedModels + 1 {
		many.Pricing[strings.Repeat("m", i+1)] = budget.Price{}
	}
	if err := many.Check(cur, host); err == nil {
		t.Error("too many prices")
	}
}

func TestHostBounds(t *testing.T) {
	b := HostBounds()
	if b.MaxConcurrent < 1 || b.MaxConcurrent > 64 || b.MaxConcurrent > runtime.NumCPU() || b.ContactTimeoutOff {
		t.Errorf("bounds = %+v", b)
	}
}

func FuzzWithSettings(f *testing.F) {
	f.Add([]byte(commentedConfig("/tmp")))
	f.Add([]byte("retention: 3\npricing: [1]\n"))
	f.Add([]byte("a: &x {b: *x}\n"))
	s := Settings{MaxConcurrent: 2, MaxPluginVMs: 2, MaxDiskMiB: 8192, RetentionJobs: 1, RetentionAge: "1h",
		ApprovalTimeout: "1m", MinScheduleInterval: "1m", ContactTimeout: "off",
		Pricing: map[string]budget.Price{"m": {InputPerMTok: 1}}}
	f.Fuzz(func(t *testing.T, data []byte) {
		// ApplySettings only gets here with a valid configuration, which
		// is at least a mapping without duplicate keys.
		var m map[string]any
		if yaml.Unmarshal(data, &m) != nil {
			return
		}
		out, err := withSettings(data, s)
		if err != nil {
			return
		}
		var got struct {
			MaxConcurrent       int                     `yaml:"maxConcurrent"`
			MaxPluginVMs        int                     `yaml:"maxPluginVMs"`
			MaxDiskMiB          int                     `yaml:"maxDiskMiB"`
			ApprovalTimeout     string                  `yaml:"approvalTimeout"`
			MinScheduleInterval string                  `yaml:"minScheduleInterval"`
			ContactTimeout      string                  `yaml:"contactTimeout"`
			Retention           Retention               `yaml:"retention"`
			Pricing             map[string]budget.Price `yaml:"pricing"`
		}
		if err := yaml.Unmarshal(out, &got); err != nil {
			t.Fatalf("result does not parse: %v\n%s", err, out)
		}
		if got.MaxConcurrent != s.MaxConcurrent || got.MaxPluginVMs != s.MaxPluginVMs || got.MaxDiskMiB != s.MaxDiskMiB ||
			got.ApprovalTimeout != s.ApprovalTimeout || got.MinScheduleInterval != s.MinScheduleInterval ||
			got.ContactTimeout != s.ContactTimeout || got.Retention.MaxJobs != s.RetentionJobs ||
			got.Retention.MaxAge != s.RetentionAge || len(got.Pricing) != 1 || got.Pricing["m"] != s.Pricing["m"] {
			t.Fatalf("settings not in the result: %+v\n%s", got, out)
		}
	})
}
