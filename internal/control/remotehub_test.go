package control

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// The pairing and device bookkeeping behind the remote listener: codes
// that are single-use and short-lived, tokens kept only as hashes,
// repeat failures blocked per IP, and a device count with a ceiling.

func testHub() (*remoteHub, *[][]Device) {
	var saves [][]Device
	h := newRemoteHub(func() time.Time { return time.Unix(1700000000, 0).UTC() },
		slog.New(slog.DiscardHandler),
		func(ds []Device) error { saves = append(saves, ds); return nil },
		func() string { return "https://hcc.lan:7443/pair?code=" })
	return h, &saves
}

func TestPairCodeSingleUse(t *testing.T) {
	h, _ := testHub()
	code, url, err := h.newPairCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 8 || strings.ContainsAny(code, "O0I1") {
		t.Errorf("code %q: want 8 characters without the ones people misread", code)
	}
	if !strings.HasPrefix(url, "https://hcc.lan:7443/pair?code="+code) {
		t.Errorf("url %q", url)
	}
	token, err := h.pair("192.168.1.50", code, "Pixel 8")
	if err != nil {
		t.Fatal(err)
	}
	if len(token) < 32 {
		t.Errorf("token %q is too short to be a secret", token)
	}
	if _, err := h.pair("192.168.1.50", code, "another"); err == nil {
		t.Error("the code was usable twice")
	}
	if _, err2 := h.pair("192.168.1.50", code, "x"); err2 == nil || !strings.Contains(err2.Error(), "used") {
		t.Errorf("second use error %v, want it to say the code was used", err2)
	}
}

func TestPairCodeExpires(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	now := base
	h := newRemoteHub(func() time.Time { return now }, slog.New(slog.DiscardHandler),
		func([]Device) error { return nil }, func() string { return "https://h/pair?code=" })
	code, _, _ := h.newPairCode()
	now = base.Add(5*time.Minute + time.Second)
	if _, err := h.pair("1.2.3.4", code, "phone"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("after the window: %v", err)
	}
}

func TestFiveWrongCodesBlockTheIP(t *testing.T) {
	h, _ := testHub()
	code, _, _ := h.newPairCode()
	for i := 0; i < 5; i++ {
		if _, err := h.pair("10.0.0.9", "WRONGCODE"[:8], "x"); err == nil {
			t.Fatal("a wrong code was accepted")
		}
	}
	if _, err := h.pair("10.0.0.9", code, "phone"); err == nil || !strings.Contains(err.Error(), "try again") {
		t.Errorf("the blocked IP got: %v", err)
	}
	if _, err := h.pair("10.0.0.8", code, "phone"); err != nil {
		t.Errorf("another IP was blocked too: %v", err)
	}
}

func TestBlockExpiresAfterFifteenMinutes(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	now := base
	h := newRemoteHub(func() time.Time { return now }, slog.New(slog.DiscardHandler),
		func([]Device) error { return nil }, func() string { return "https://h/pair?code=" })
	for i := 0; i < 5; i++ {
		_, _ = h.pair("10.0.0.9", "ABCDEFGH", "x")
	}
	now = base.Add(15*time.Minute + time.Second)
	code, _, _ := h.newPairCode() // the first code aged out too
	if _, err := h.pair("10.0.0.9", code, "phone"); err != nil {
		t.Errorf("after the block window: %v", err)
	}
}

func TestDeviceTokenHashedRemovedImmediate(t *testing.T) {
	h, saves := testHub()
	code, _, _ := h.newPairCode()
	token, err := h.pair("10.0.0.9", code, "Pixel 8")
	if err != nil {
		t.Fatal(err)
	}
	name, ok := h.check(token)
	if !ok || name != "Pixel 8" {
		t.Fatalf("check(%q) = %q, %v", token, name, ok)
	}
	if len(*saves) == 0 {
		t.Fatal("the device was never persisted")
	}
	last := (*saves)[len(*saves)-1]
	if len(last) != 1 || last[0].TokenHash == token || last[0].TokenHash == "" || len(last[0].TokenHash) != 64 {
		t.Errorf("stored devices: %+v", last)
	}
	if err := h.remove("Pixel 8"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.check(token); ok {
		t.Error("a removed device still works")
	}
	final := (*saves)[len(*saves)-1]
	for _, d := range final {
		if d.Name == "Pixel 8" {
			t.Errorf("the save after the removal still carried the device: %+v", d)
		}
	}
}

func TestTokenStaleAfterThirtyDays(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	now := base
	h := newRemoteHub(func() time.Time { return now }, slog.New(slog.DiscardHandler),
		func([]Device) error { return nil }, func() string { return "https://h/pair?code=" })
	code, _, _ := h.newPairCode()
	token, _ := h.pair("10.0.0.9", code, "phone")
	now = base.Add(30*24*time.Hour + time.Hour)
	if _, ok := h.check(token); ok {
		t.Error("a token unused for 30 days still works")
	}
}

func TestDeviceLimit(t *testing.T) {
	h, _ := testHub()
	for i := 0; i < MaxDevices; i++ {
		code, _, _ := h.newPairCode()
		if _, err := h.pair("10.0.0.9", code, "phone"); err != nil {
			t.Fatalf("device %d: %v", i, err)
		}
	}
	code, _, _ := h.newPairCode()
	if _, err := h.pair("10.0.0.9", code, "phone"); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("device %d: %v", MaxDevices+1, err)
	}
}

func TestPairNameChecked(t *testing.T) {
	h, _ := testHub()
	code, _, _ := h.newPairCode()
	if _, err := h.pair("10.0.0.9", code, ""); err == nil {
		t.Error("an empty device name was accepted")
	}
	code, _, _ = h.newPairCode()
	if _, err := h.pair("10.0.0.9", code, strings.Repeat("x", 41)); err == nil {
		t.Error("a 41-character name was accepted")
	}
}

func TestLoadDevicesFromConfig(t *testing.T) {
	h, _ := testHub()
	h.load([]Device{{Name: "old phone", TokenHash: hashToken("tok"), Created: time.Unix(1700000000, 0).UTC()}})
	if name, ok := h.check("tok"); !ok || name != "old phone" {
		t.Errorf("a device from the config file does not work: %q %v", name, ok)
	}
}

func TestBadTokensBlockTheIP(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	now := base
	h := newRemoteHub(func() time.Time { return now }, slog.New(slog.DiscardHandler),
		func([]Device) error { return nil }, func() string { return "https://h/pair?code=" })
	for i := 0; i < 5; i++ {
		if h.blocked("10.0.0.9") {
			t.Fatalf("blocked after only %d", i)
		}
		h.badToken("10.0.0.9")
	}
	if !h.blocked("10.0.0.9") {
		t.Error("five bad tokens did not block the address")
	}
	if h.blocked("10.0.0.8") {
		t.Error("another address was blocked too")
	}
	now = base.Add(15*time.Minute + time.Second)
	if h.blocked("10.0.0.9") {
		t.Error("the block outlived its fifteen minutes")
	}
}

func TestFailureEntriesExpireAway(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	now := base
	h := newRemoteHub(func() time.Time { return now }, slog.New(slog.DiscardHandler),
		func([]Device) error { return nil }, func() string { return "https://h/pair?code=" })
	for i := 0; i < 50; i++ {
		h.badToken(fmt.Sprintf("10.0.%d.%d", i/256, i%256))
	}
	now = base.Add(2 * time.Hour)
	h.badToken("10.9.9.9") // any touch sweeps
	h.mu.Lock()
	n := len(h.fails)
	h.mu.Unlock()
	if n > 2 {
		t.Errorf("%d failure entries an hour after everyone gave up", n)
	}
}

// A device name goes into the CC log and the Settings list. Names with
// newlines could forge log lines; invisible and format characters
// (zero-width, bidi overrides) spoof what the list appears to say.
func TestPairRefusesUnreadableNames(t *testing.T) {
	h, _ := testHub()
	next := func() string {
		c, _, err := h.newPairCode()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	bad := []string{"", "a\nb", "a\tb", "del\x7f", "bad\u202ename", "zero\u200bwidth", strings.Repeat("x", 41)}
	for i, name := range bad {
		ip := fmt.Sprintf("10.0.0.%d", i+1) // one address each: the fifth failure would block it
		if _, err := h.pair(ip, next(), name); err == nil {
			t.Errorf("name %q was accepted", name)
		}
	}
	if _, err := h.pair("10.0.9.9", next(), "Pixel 8 “Pro”"); err != nil {
		t.Errorf("a plain name with a space and quotes was refused: %v", err)
	}
}
