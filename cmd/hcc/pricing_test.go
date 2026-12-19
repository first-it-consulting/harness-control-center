package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pricingConfig is a runner.yaml the CLI can load: the socket names a
// path nothing listens on, so the daemon-less face is the one tested.
// Every path is joined, never concatenated with a "/": on Windows a
// slash between backslashes is not a clean separator, and the config
// validation refuses any path Clean would rewrite into another one.
func pricingConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	config := filepath.Join(dir, "runner.yaml")
	text := "target: local\nmaxConcurrent: 1\nrunnerUser: me\nsocket: " + filepath.Join(dir, "r.sock") +
		"\nstateDir: " + filepath.Join(dir, "state") + "\n" +
		"toolsDenyFile: " + filepath.Join(dir, "tools-deny") + "\nprovider: vz\n" +
		"vz: {stagingDir: " + filepath.Join(dir, "staging") + ", imageRoot: " + filepath.Join(dir, "images") + "}\n" +
		"images: {base: {kernel: " + filepath.Join(dir, "images", "Image") + ", rootfs: " + filepath.Join(dir, "images", "base.ext4") + "}}\n"
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return config
}

// TestCmdRunnerPricingSavesWithoutADaemon is ADR-0030's face for a runner
// that is down: with no daemon answering the socket the CLI writes the
// table into the file, for the runner's next start, and says so.
func TestCmdRunnerPricingSavesWithoutADaemon(t *testing.T) {
	config := pricingConfig(t)
	var out, errb bytes.Buffer
	code := cmdRunnerPricing([]string{"set", "--config", config},
		strings.NewReader(`{"m":{"input":3,"output":15}}`), &out, &errb)
	if code != exitOK {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "next start") {
		t.Errorf("the face does not say the runner is down: %q", out.String())
	}
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "m: {input: 3, output: 15}") {
		t.Errorf("the table is not in the file:\n%s", data)
	}
	if !strings.Contains(string(data), "target: local") {
		t.Errorf("the file's own words did not survive:\n%s", data)
	}
}

// TestCmdRunnerPricingRefusesBadTables: a table that is not a mapping, or
// holds a price the bounds refuse, is refused with the file left alone.
func TestCmdRunnerPricingRefusesBadTables(t *testing.T) {
	config := pricingConfig(t)
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`not json`, `{"m":{"input":-1}}`, `{"m":{"nope":1}}`} {
		var out, errb bytes.Buffer
		if code := cmdRunnerPricing([]string{"set", "--config", config}, strings.NewReader(body), &out, &errb); code != exitInvalid {
			t.Errorf("%s: code %d, want a refusal: %s", body, code, errb.String())
		}
	}
	if after, _ := os.ReadFile(config); string(after) != string(before) {
		t.Error("a refused table wrote the file")
	}
}
