package control

// The bookkeeping behind the remote listener: pairing codes that are
// single-use and short-lived, device tokens kept only as SHA-256 hashes
// with a 30-day sliding window, and a per-IP failure count that blocks
// repeat guessers for a quarter of an hour.

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	pairCodeTTL = 5 * time.Minute
	pairMaxFail = 5
	pairBlock   = 15 * time.Minute
	pairCodes   = 8
	deviceTTL   = 30 * 24 * time.Hour
	// deviceSaveEvery bounds how often a last-seen touch is written out.
	deviceSaveEvery = time.Minute
)

// pairAlphabet has no characters people misread off a screen: no O, 0,
// I or 1.
const pairAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

type remoteHub struct {
	now      func() time.Time
	log      *slog.Logger
	save     func([]Device) error
	pairBase func() string // "https://host:port/pair?code="

	mu       sync.Mutex
	devices  map[string]*Device // by token hash
	codes    map[string]time.Time
	fails    map[string]*failState // ip -> wrong-code count and block
	lastSave time.Time
}

func newRemoteHub(now func() time.Time, log *slog.Logger, save func([]Device) error, pairBase func() string) *remoteHub {
	return &remoteHub{now: now, log: log, save: save, pairBase: pairBase,
		devices: map[string]*Device{}, codes: map[string]time.Time{}, fails: map[string]*failState{}}
}

// failState counts failed pairing attempts from one address: five fill
// the count, and the block they earn lasts a quarter of an hour.
type failState struct {
	count int
	until time.Time
	// touch is the last failure time: an address that gave up fades
	// out of the map instead of accumulating forever.
	touch time.Time
}

// blocked says whether address ip is inside a failure block window.
func (h *remoteHub) blocked(ip string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.fails[ip]
	return ok && st.until.After(h.now())
}

// badToken records one failed API call from ip: five of them, like the
// pairing codes, block the address for a quarter of an hour.
func (h *remoteHub) badToken(ip string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bumpLocked(ip)
}

// bumpLocked counts one failure from ip and sweeps addresses that fell
// silent a block-window ago; callers hold h.mu.
func (h *remoteHub) bumpLocked(ip string) {
	now := h.now()
	for k, st := range h.fails {
		if now.Sub(st.touch) > pairBlock && !st.until.After(now) {
			delete(h.fails, k)
		}
	}
	st, ok := h.fails[ip]
	if !ok {
		st = &failState{}
		h.fails[ip] = st
	}
	st.touch = now
	st.count++
	if st.count >= pairMaxFail {
		st.count = 0
		st.until = now.Add(pairBlock)
	}
}

// load adopts the devices from the config file at startup.
func (h *remoteHub) load(devs []Device) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range devs {
		d := devs[i]
		h.devices[d.TokenHash] = &d
	}
}

// newPairCode issues the one-time code a desktop shows and a phone
// types; the returned URL is what the QR code carries.
func (h *remoteHub) newPairCode() (code, url string, err error) {
	for {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return "", "", err
		}
		cb := make([]byte, 8)
		for i, x := range b {
			cb[i] = pairAlphabet[int(x)%len(pairAlphabet)]
		}
		code = string(cb)
		h.mu.Lock()
		_, taken := h.codes[code]
		if !taken {
			for c, exp := range h.codes {
				if !exp.After(h.now()) {
					delete(h.codes, c)
				}
			}
			for len(h.codes) >= pairCodes { // expire the one closest to its end
				oldest, until := "", h.now().Add(time.Hour)
				for c, exp := range h.codes {
					if exp.Before(until) {
						oldest, until = c, exp
					}
				}
				delete(h.codes, oldest)
			}
			h.codes[code] = h.now().Add(pairCodeTTL)
			h.mu.Unlock()
			return code, h.pairBase() + code, nil
		}
		h.mu.Unlock()
	}
}

// pair redeems a code for one device. Every rejection counts against ip.
func (h *remoteHub) pair(ip, code, name string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if st, ok := h.fails[ip]; ok && st.until.After(h.now()) {
		return "", errors.New("too many failed attempts from this address; try again later")
	}
	fail := func(err error) (string, error) {
		h.bumpLocked(ip)
		return "", err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 40 || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return fail(errors.New("the device name must be 1-40 readable characters"))
	}
	exp, ok := h.codes[code]
	if !ok {
		return fail(errors.New("that code was never issued or has been used"))
	}
	delete(h.codes, code) // single use, right or wrong
	if !exp.After(h.now()) {
		return fail(errors.New("that code has expired; ask for a new one"))
	}
	if len(h.devices) >= MaxDevices {
		return "", fmt.Errorf("at most %d devices can be paired; remove one first", MaxDevices)
	}
	token := randomToken()
	now := h.now()
	d := &Device{Name: name, TokenHash: hashToken(token), Created: now, LastSeen: now}
	h.devices[d.TokenHash] = d
	delete(h.fails, ip)
	h.log.Info("paired a device", "name", name, "ip", ip)
	if err := h.persistLocked(); err != nil {
		delete(h.devices, d.TokenHash)
		return "", err
	}
	return token, nil
}

// check resolves a device token; ok=false means "pair again".
func (h *remoteHub) check(token string) (name string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, found := h.devices[hashToken(token)]
	if !found {
		return "", false
	}
	ref := d.Created
	if d.LastSeen.After(ref) {
		ref = d.LastSeen
	}
	if !h.now().Before(ref.Add(deviceTTL)) {
		delete(h.devices, d.TokenHash)
		_ = h.persistLocked()
		return "", false
	}
	d.LastSeen = h.now()
	if h.now().Sub(h.lastSave) >= deviceSaveEvery {
		_ = h.persistLocked()
	}
	return d.Name, true
}

// removeByHash unpair one exact device: two phones may carry the same
// name, and "remove this device" means this one, not whichever entry the
// list happens to look at first.
func (h *remoteHub) removeByHash(hash string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, found := h.devices[hash]
	if !found {
		return fmt.Errorf("no paired device with that token")
	}
	delete(h.devices, hash)
	h.log.Info("removed a paired device", "name", d.Name)
	return h.persistLocked()
}

func (h *remoteHub) remove(name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for hash, d := range h.devices {
		if d.Name == name {
			delete(h.devices, hash)
			h.log.Info("removed a paired device", "name", name)
			return h.persistLocked()
		}
	}
	return fmt.Errorf("no paired device called %q", name)
}

func (h *remoteHub) list() []Device {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Device, 0, len(h.devices))
	for _, d := range h.devices {
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b Device) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// persistLocked writes the device list out; callers hold h.mu.
func (h *remoteHub) persistLocked() error {
	devs := make([]Device, 0, len(h.devices))
	for _, d := range h.devices {
		devs = append(devs, *d)
	}
	slices.SortFunc(devs, func(a, b Device) int { return strings.Compare(a.Name, b.Name) })
	if err := h.save(devs); err != nil {
		return err
	}
	h.lastSave = h.now()
	return nil
}
