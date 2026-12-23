package egress

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/credentials"
)

type actEv struct {
	host    string
	port    int
	allowed bool
	rule    string
}

// Every refusal passes refuse, every allowance the point after the
// resolve check: the Activity hook must see each decision once, with the
// closed rule word of its kind and nothing else.
func TestEgressActivitySeesEveryDecision(t *testing.T) {
	var mu sync.Mutex
	var got []actEv
	act := func(host string, port int, allowed bool, rule string) {
		mu.Lock()
		got = append(got, actEv{host, port, allowed, rule})
		mu.Unlock()
	}
	addr, _, _ := startProxy(t, func(p *Proxy) { p.Activity = act })

	if code, c, _ := connect(t, addr, "allowed.example:443"); code != 200 {
		t.Fatalf("allowed CONNECT got %d", code)
	} else {
		_ = c.Close()
	}
	if code, c, _ := connect(t, addr, "other.example:443"); code != 403 {
		t.Fatalf("allowlist refusal got %d, want 403", code)
	} else {
		_ = c.Close()
	}
	if code, c, _ := connect(t, addr, "meta.cdn.example:8443"); code != 403 {
		t.Fatalf("blocked-address refusal got %d, want 403", code)
	} else {
		_ = c.Close()
	}
	if code, c, _ := connect(t, addr, "gone.cdn.example:8443"); code != 502 {
		t.Fatalf("resolve failure got %d, want 502", code)
	} else {
		_ = c.Close()
	}
	// A plain request instead of CONNECT: refused before any host matters.
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(c, "GET http://anything.example/ HTTP/1.1\r\nHost: anything.example\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	_ = c.Close()
	if resp.StatusCode != 405 {
		t.Fatalf("plain request got %d, want 405", resp.StatusCode)
	}

	want := []actEv{
		{"allowed.example", 443, true, ""},
		{"other.example", 443, false, "allowlist"},
		{"meta.cdn.example", 8443, false, "addresses"},
		{"gone.cdn.example", 8443, false, "resolve"},
		{"anything.example", 80, false, "method"},
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("the hook saw %d decisions (%v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("decision %d is %+v, want %+v", i, got[i], w)
		}
	}
}

// The method-refusal host arrives as req.Host ("anything.example" above)
// or empty; a CONNECT target that is not host:port gets the target rule
// with whatever text came along, which the runner side drops by grammar.
func TestEgressActivityTargetRule(t *testing.T) {
	var mu sync.Mutex
	var got []actEv
	addr, _, _ := startProxy(t, func(p *Proxy) {
		p.Activity = func(host string, port int, allowed bool, rule string) {
			mu.Lock()
			got = append(got, actEv{host, port, allowed, rule})
			mu.Unlock()
		}
	})
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(c, "CONNECT not-a-host-port HTTP/1.1\r\nHost: x\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	_ = c.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("bad target got %d, want 400", resp.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].allowed || got[0].rule != "target" {
		t.Fatalf("hook saw %+v, want one denied decision with rule target", got)
	}
}

// A model server on plain http (what the user runs on the LAN) is
// allowed inside resolveChecked, the one point both the CONNECT way and
// the forwarded plain way pass through.
func TestEgressActivityPlainHTTPAllowed(t *testing.T) {
	var mu sync.Mutex
	var got []actEv
	act := func(host string, port int, allowed bool, rule string) {
		mu.Lock()
		got = append(got, actEv{host, port, allowed, rule})
		mu.Unlock()
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	addr, _, _ := startProxy(t, func(p *Proxy) {
		p.Activity = act
		p.Credentials = map[string]credentials.Credential{
			"allowed.example": {Name: "llm", Hosts: []string{"allowed.example"}, Scheme: "http", Port: 443, Header: "x-api-key", Value: "zz-not-a-real-secret"},
		}
		p.Dial = func(ctx context.Context, _ netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", upstream.Listener.Addr().String())
		}
	})
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(c, "GET http://allowed.example:443/v1/x HTTP/1.1\r\nHost: allowed.example:443\r\n\r\n")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].host != "allowed.example" || got[0].port != 443 || !got[0].allowed || got[0].rule != "" {
		t.Errorf("the plain way gave %v, want one allowed decision for allowed.example:443", got)
	}
}

// The guest checks that the proxy is there by connecting and closing
// without a byte. That is no request and no denial: it must not write an
// event. A half-written request line stays a malformed refusal.
func TestEgressActivityEmptyConnection(t *testing.T) {
	var mu sync.Mutex
	var got []actEv
	act := func(host string, port int, allowed bool, rule string) {
		mu.Lock()
		got = append(got, actEv{host, port, allowed, rule})
		mu.Unlock()
	}
	addr, _, _ := startProxy(t, func(p *Proxy) { p.Activity = act })

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	c2, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_ = c2.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(c2, "GET ht")
	_ = c2.Close()
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].rule != "malformed" {
		t.Errorf("the empty connection and the half request gave %v, want exactly one malformed event", got)
	}
}
