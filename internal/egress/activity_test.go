package egress

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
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
