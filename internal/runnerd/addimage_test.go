package runnerd

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestApplyImage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	path, _ := writeSettingsConfig(t)
	const dir = "/var/lib/hcc/images/claude-code-wolfi/"
	img := ImageConfig{Kernel: "/var/lib/hcc/images/base/vmlinux", RootFS: dir + "rootfs.ext4",
		Tools: &ToolsConfig{Drive: dir + "tools.ext4", Packages: dir + "tools.txt"}}
	for range 2 { // the second time it is there already
		if err := ApplyImage(path, "claude-code-wolfi", img); err != nil {
			t.Fatal(err)
		}
	}
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	got := c.Images["claude-code-wolfi"]
	if len(c.Images) != 2 || got.Kernel != img.Kernel || got.RootFS != img.RootFS || got.Tools == nil || got.Tools.Drive != img.Tools.Drive || got.Tools.Packages != img.Tools.Packages {
		t.Errorf("images = %+v", c.Images)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"# Managed by install-runner.sh.", "# keep me", "old-model"} {
		if !strings.Contains(string(data), keep) {
			t.Errorf("lost %q", keep)
		}
	}

	// What the runner would not start with never reaches the file.
	for name, bad := range map[string]ImageConfig{
		"../x":  img,
		"other": {Kernel: "relative", RootFS: img.RootFS},
		"away":  {Kernel: "/etc/passwd", RootFS: "/etc/passwd"},
	} {
		if err := ApplyImage(path, name, bad); err == nil {
			t.Errorf("%s was added", name)
		}
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(data) {
		t.Errorf("a refused image changed the file (%v)", err)
	}

	// And out again: the file is what it was, the comments too.
	for range 2 {
		if err := DropImage(path, "claude-code-wolfi"); err != nil {
			t.Fatal(err)
		}
	}
	c, err = LoadConfig(path)
	if err != nil || len(c.Images) != 1 {
		t.Errorf("after dropping it: %v, %v", c, err)
	}
	if last, err := os.ReadFile(path); err != nil || !strings.Contains(string(last), "# keep me") || strings.Contains(string(last), "wolfi") {
		t.Errorf("after dropping it (%v):\n%s", err, last)
	}
}
