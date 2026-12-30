package egress

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func hostN(i int) string { return fmt.Sprintf("h%d.example", i) }

// newErrProxy returns a proxy whose model host is "api.model", for the
// counting rules that care which host answered.
func newErrProxy() *Proxy { return &Proxy{ModelHost: "api.model", ModelPort: 443} }

func counts(p *Proxy, host string) (HostError, bool) {
	for _, e := range p.HostErrors() {
		if e.Host == host {
			return e, true
		}
	}
	return HostError{}, false
}

func TestHostErrorServerAndRateLimitCountForAnyHost(t *testing.T) {
	p := newErrProxy()
	p.noteStatus("api.other", 503)
	p.noteStatus("api.other", 503)
	p.noteStatus("api.other", 429)
	e, ok := counts(p, "api.other")
	if !ok || e.Count != 3 {
		t.Fatalf("a non-model host's 5xx/429 did not count: %+v", p.HostErrors())
	}
	// The newest status describes the streak.
	if e.Code != 429 {
		t.Errorf("the streak should show the newest status, got %d", e.Code)
	}
}

func TestHostErrorAuthOnlyCountsForTheModelHost(t *testing.T) {
	p := newErrProxy()
	p.noteStatus("api.model", 401)
	p.noteStatus("api.model", 403)
	if _, ok := counts(p, "api.model"); !ok {
		t.Fatalf("the model host's 401/403 did not count: %+v", p.HostErrors())
	}
	p.noteStatus("some.random", 401)
	if _, ok := counts(p, "some.random"); ok {
		t.Errorf("a 401 from a non-model host must not count: %+v", p.HostErrors())
	}
}

func TestHostErrorOtherClientStatusesIgnored(t *testing.T) {
	p := newErrProxy()
	p.noteStatus("api.model", 400)
	p.noteStatus("api.model", 404)
	p.noteStatus("api.model", 302)
	if got := p.HostErrors(); len(got) != 0 {
		t.Errorf("4xx (other than 401/403/429) and 3xx must not count: %+v", got)
	}
}

func TestHostErrorClearedOnNextOK(t *testing.T) {
	p := newErrProxy()
	// The lead's case: a fake upstream that answers 503 twice, then 200.
	p.noteStatus("api.model", 503)
	p.noteStatus("api.model", 503)
	if _, ok := counts(p, "api.model"); !ok {
		t.Fatal("the 503 streak was not recorded")
	}
	p.noteStatus("api.model", 200)
	if got := p.HostErrors(); len(got) != 0 {
		t.Errorf("a 2xx must clear the host's streak, got %+v", got)
	}
}

func TestHostErrorConnectAndTLSCountAndClear(t *testing.T) {
	p := newErrProxy()
	p.noteFailure(context.Background(), "api.any", "connect")
	p.noteFailure(context.Background(), "api.any", "tls")
	e, ok := counts(p, "api.any")
	if !ok || e.Count != 2 || e.Code != 0 || e.Kind != "tls" {
		t.Fatalf("connect/TLS failures did not fold into one streak: %+v", p.HostErrors())
	}
	p.noteStatus("api.any", 200)
	if got := p.HostErrors(); len(got) != 0 {
		t.Errorf("a 2xx must clear a connect/TLS streak, got %+v", got)
	}
}

func TestHostErrorSinceIsFirstAndSortsByTime(t *testing.T) {
	p := newErrProxy()
	p.noteStatus("z.host", 500) // first
	p.noteStatus("a.host", 500) // second
	// Told apart by hand: a coarse clock (Windows) gives both the same time.
	p.hostErr["a.host"].Since = p.hostErr["z.host"].Since.Add(time.Second)
	all := p.HostErrors()
	if len(all) != 2 {
		t.Fatalf("want two hosts in trouble, got %+v", all)
	}
	// Soonest-trouble first: z.host began before a.host.
	if all[0].Host != "z.host" || all[1].Host != "a.host" {
		t.Errorf("snapshot not ordered by since: %+v", all)
	}
}

// A dial that fails because the job ended is not trouble with the host: the
// cancelled context must not leave "could not be reached" on the job.
func TestHostErrorCancellationIsNotTrouble(t *testing.T) {
	p := newErrProxy()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the run is over
	p.noteFailure(ctx, "api.model", "connect")
	if got := p.HostErrors(); len(got) != 0 {
		t.Errorf("a failure on a cancelled context must not count: %+v", got)
	}
}

// A wildcard egress the agent fails on endlessly cannot grow the map without
// bound: past the cap, new hosts are dropped.
func TestHostErrorMapIsCapped(t *testing.T) {
	p := newErrProxy()
	for i := range maxHostErr + 10 {
		p.noteStatus(hostN(i), 503)
	}
	if got := len(p.HostErrors()); got != maxHostErr {
		t.Errorf("streaks grew past the cap: got %d, want %d", got, maxHostErr)
	}
}

// The host name comes from the agent's CONNECT, so it is neutralised before it
// can reach a terminal or the UI through the job.
func TestHostErrorHostNameIsNeutralised(t *testing.T) {
	p := newErrProxy()
	p.noteStatus("evil\x1b[31m.host", 503)
	he := p.HostErrors()
	if len(he) != 1 {
		t.Fatalf("want one entry, got %+v", he)
	}
	if strings.ContainsRune(he[0].Host, 0x1b) {
		t.Errorf("an escape survived into the host name: %q", he[0].Host)
	}
}

// Only macOS, only "no route to host", only an address in a private network:
// everywhere else that switch does not exist and naming it would mislead.
func TestConnectKind(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	noRoute := &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}
	for _, tt := range []struct {
		goos, addr string
		err        error
		want       string
	}{
		{"darwin", "10.0.0.9", noRoute, "local-network"},
		{"darwin", "::ffff:192.168.1.9", fmt.Errorf("upstream: %w", noRoute), "local-network"},
		{"darwin", "10.0.0.9", refused, "connect"},
		{"darwin", "203.0.113.9", noRoute, "connect"},
		{"linux", "10.0.0.9", noRoute, "connect"},
	} {
		if got := connectKind(tt.goos, tt.err, netip.MustParseAddr(tt.addr)); got != tt.want {
			t.Errorf("%s %s %v: %q, want %q", tt.goos, tt.addr, tt.err, got, tt.want)
		}
	}
}
