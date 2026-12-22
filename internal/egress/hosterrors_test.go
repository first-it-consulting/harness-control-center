package egress

import "testing"

// newErrProxy returns a proxy whose model host is "api.model", for the
// counting rules that care which host answered.
func newErrProxy() *Proxy { return &Proxy{ModelHost: "api.model", ModelPort: 443} }

func counts(p *Proxy, host string) (HostError, int, bool) {
	all := p.HostErrors()
	for i, e := range all {
		if e.Host == host {
			return e, i, true
		}
	}
	return HostError{}, -1, false
}

func TestHostErrorServerAndRateLimitCountForAnyHost(t *testing.T) {
	p := newErrProxy()
	p.noteStatus("api.other", 503)
	p.noteStatus("api.other", 503)
	p.noteStatus("api.other", 429)
	e, _, ok := counts(p, "api.other")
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
	if _, _, ok := counts(p, "api.model"); !ok {
		t.Fatalf("the model host's 401/403 did not count: %+v", p.HostErrors())
	}
	p.noteStatus("some.random", 401)
	if _, _, ok := counts(p, "some.random"); ok {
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
	if _, _, ok := counts(p, "api.model"); !ok {
		t.Fatal("the 503 streak was not recorded")
	}
	p.noteStatus("api.model", 200)
	if got := p.HostErrors(); len(got) != 0 {
		t.Errorf("a 2xx must clear the host's streak, got %+v", got)
	}
}

func TestHostErrorConnectAndTLSCountAndClear(t *testing.T) {
	p := newErrProxy()
	p.noteFailure("api.any", "connect")
	p.noteFailure("api.any", "tls")
	e, _, ok := counts(p, "api.any")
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
	all := p.HostErrors()
	if len(all) != 2 {
		t.Fatalf("want two hosts in trouble, got %+v", all)
	}
	// Soonest-trouble first: z.host began before a.host.
	if all[0].Host != "z.host" || all[1].Host != "a.host" {
		t.Errorf("snapshot not ordered by since: %+v", all)
	}
}
