package egress

import (
	"sort"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// HostError is one host's current streak of trouble, as the proxy saw it on
// the way to the model and back. It answers "why does a running agent look
// stuck": the model server may be answering 503, or rejecting the key, while
// the agent quietly retries. The streak clears the moment that host answers
// 2xx again, so what is shown is trouble that is happening now (or killed the
// run), not history.
//
// Code is the HTTP status for a status streak, or 0 for a connect/TLS failure,
// which has no status. Kind is "" for a status, or "connect"/"tls" for a
// failure. Count is how many times since Since, and Since is when the streak
// began.
type HostError struct {
	Host  string    `json:"host"`
	Code  int       `json:"code,omitempty"`
	Kind  string    `json:"kind,omitempty"`
	Count int       `json:"count"`
	Since time.Time `json:"since"`
}

// countsStatus says whether a host's HTTP status counts as trouble worth
// showing. Server-side failures (5xx) and rate limits (429) count for any
// host. A rejected or forbidden key (401/403) counts only for the model host:
// the agent may reach plenty of hosts that answer 401 to it for its own
// reasons, and that is not the run being unhealthy. Any other 4xx is the
// agent's business, not a symptom, and 2xx/3xx clear the streak.
func (p *Proxy) countsStatus(host string, code int) bool {
	switch {
	case code >= 500 || code == 429:
		return true
	case (code == 401 || code == 403) && p.ModelHost != "" && host == p.ModelHost:
		return true
	default:
		return false
	}
}

// noteStatus records one response status from host. A 2xx ends that host's
// streak; a trouble status extends or starts one; anything else is ignored.
func (p *Proxy) noteStatus(host string, code int) {
	host = spec.NormalizeHost(host)
	if code >= 200 && code < 300 {
		p.herrMu.Lock()
		delete(p.hostErr, host)
		p.herrMu.Unlock()
		return
	}
	if !p.countsStatus(host, code) {
		return
	}
	p.herrMu.Lock()
	defer p.herrMu.Unlock()
	p.noteLocked(host, code, "")
}

// noteFailure records a connect or TLS failure for host (kind is "connect"
// or "tls"). These count for any host: a host the agent cannot reach at all
// is trouble whatever it is. A later 2xx from that host clears it.
func (p *Proxy) noteFailure(host, kind string) {
	p.herrMu.Lock()
	defer p.herrMu.Unlock()
	p.noteLocked(spec.NormalizeHost(host), 0, kind)
}

// noteLocked folds one event into the per-host streak. p.herrMu must be held.
// The newest status or failure describes the streak; the count and Since
// accumulate from when it began.
func (p *Proxy) noteLocked(host string, code int, kind string) {
	if p.hostErr == nil {
		p.hostErr = make(map[string]*HostError)
	}
	if e, ok := p.hostErr[host]; ok {
		e.Code, e.Kind, e.Count = code, kind, e.Count+1
		return
	}
	p.hostErr[host] = &HostError{Host: host, Code: code, Kind: kind, Count: 1, Since: time.Now()}
}

// HostErrors returns a snapshot of the hosts in trouble, soonest-trouble
// first. The runner reads it while the job runs and once more when it ends, so
// the live page and the finished record both show it.
func (p *Proxy) HostErrors() []HostError {
	p.herrMu.Lock()
	defer p.herrMu.Unlock()
	out := make([]HostError, 0, len(p.hostErr))
	for _, e := range p.hostErr {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.Before(out[j].Since)
		}
		return out[i].Host < out[j].Host
	})
	return out
}
