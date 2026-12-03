// Command phone-shots serves the real web app against canned answers, so
// the phone-layout screenshots show the real pages without a runner or a
// VM. It listens on loopback only, holds no secrets, and is a tool for
// making pictures, not part of the Control Center.
//
//	go run ./hack/phone-shots            # http://127.0.0.1:7899
package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	addr := "127.0.0.1:7899"
	if len(os.Args) > 1 {
		addr = os.Args[1]
		if !strings.Contains(addr, ":") { // a bare port would bind every interface
			addr = "127.0.0.1:" + addr
		}
	}
	mux := http.NewServeMux()
	web := os.DirFS("internal/control/web")
	mux.Handle("GET /", http.FileServerFS(web))
	mux.HandleFunc("GET /seed", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8">
<script>localStorage.setItem("hcc-device-token","shot-device-token");location.replace("/#/");</script>
<p>Seeded.</p>`)
	})
	mux.HandleFunc("GET /vsize", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><body style="margin:0"><script>
document.body.innerHTML = "<h1 style='font:28px monospace'>" + window.innerWidth + "x" + window.innerHeight +
  " dpr" + window.devicePixelRatio + " sw" + document.documentElement.scrollWidth + "</h1>";
</script></body>`)
	})
	mux.HandleFunc("GET /probe", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><body><script>
const f = document.createElement("iframe");
f.style.cssText = "width:390px;height:844px";
f.src = location.hash ? "/" + decodeURIComponent(location.hash.slice(1)) : "/#/agents";
document.body.append(f);
f.onload = () => setTimeout(() => {
  const d = f.contentDocument;
  const wide = [];
  for (const e of d.querySelectorAll("*")) {
    const r = e.getBoundingClientRect();
    if (r.right > 391 || r.width > 391) {
      wide.push(e.tagName + "." + String(e.className).slice(0, 30) + " w=" + Math.round(r.width) + " right=" + Math.round(r.right));
    }
  }
  const pre = document.createElement("pre");
  pre.textContent = "scrollWidth=" + d.documentElement.scrollWidth + "\n" + wide.slice(0, 20).join("\n");
  document.body.append(pre);
}, 1500);
</script></body>`)
	})
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"valid":true}`)
		case "/api/me":
			fmt.Fprint(w, `{"name":"Pixel 8"}`)
		case "/api/devices":
			fmt.Fprint(w, `{"devices":[{"name":"Pixel 8","created":"2026-12-02T09:00:00Z","lastSeen":"`+now(-3*time.Minute)+`"},{"name":"Office Mac","created":"2026-11-20T09:00:00Z","lastSeen":"`+now(-2*time.Hour)+`"}]}`)
		case "/api/agents":
			fmt.Fprint(w, `{"agents":[
			 {"name":"review-bot","status":"needs_you","runner":"hcc-dev","description":"reads new pull requests and drafts a review","approvals":1,"lastEvent":"`+now(-2*time.Minute)+`"},
			 {"name":"haiku","status":"running","runner":"hcc-dev","description":"writes a haiku about sandboxes","lastEvent":"`+now(-40*time.Second)+`"},
			 {"name":"nightly-digest","status":"scheduled","runner":"hcc-dev","description":"collects yesterday's runs into a digest","nextRun":"`+now(9*time.Hour)+`","lastEvent":"`+now(-20*time.Hour)+`"},
			 {"name":"link-check","status":"idle","runner":"hcc-dev","description":"checks the links in the docs","lastEvent":"`+now(-3*time.Hour)+`"},
			 {"name":"old-import","status":"failed","runner":"hcc-dev","description":"imports the legacy notes","lastEvent":"`+now(-30*time.Hour)+`"}],
			 "errors":{}}`)
		case "/api/jobs":
			fmt.Fprint(w, `{"jobs":[
			 {"id":"j7","harness":"review-bot","runner":"hcc-dev","state":"waiting","created":"`+now(-6*time.Minute)+`","started":"`+now(-5*time.Minute)+`"},
			 {"id":"j6","harness":"haiku","runner":"hcc-dev","state":"running","created":"`+now(-2*time.Minute)+`","started":"`+now(-90*time.Second)+`"},
			 {"id":"j5","harness":"link-check","runner":"hcc-dev","state":"succeeded","created":"`+now(-3*time.Hour)+`","started":"`+now(-3*time.Hour)+`","finished":"`+now(-170*time.Minute)+`","usage":{"inputTokens":4200,"outputTokens":900,"costUSD":0.0412,"costKnown":true},"results":{"files":3}}],
			 "errors":{}}`)
		case "/api/approvals":
			fmt.Fprint(w, `{"approvals":[{"id":"ap3","jobId":"j7","runner":"hcc-dev","harness":"review-bot","actions":["http.post"],
			 "method":"POST","host":"api.github.com","path":"/repos/acme/tool/pulls/12/comments",
			 "details":["the comment body, 240 words, drafted from the diff"],
			 "expires":"`+now(4*time.Minute)+`"}]}`)
		case "/api/approvals/decisions":
			fmt.Fprint(w, `{"decisions":[{"id":"ap2","jobId":"j7","runner":"hcc-dev","harness":"review-bot","approved":false,
			 "decidedBy":"you","reason":"too broad, ask for the file first","decided":"`+now(-3*time.Minute)+`",
			 "method":"GET","host":"api.github.com","path":"/repos/acme/tool/pulls","actions":["http.get"]}]}`)
		case "/api/schedules":
			fmt.Fprint(w, `{"schedules":[{"id":"s1","runner":"hcc-dev","harness":"nightly-digest","cron":"30 4 * * *","state":"active",
			 "runs":12,"nextRun":"`+now(9*time.Hour)+`","lastJob":"j4"}],"errors":{}}`)
		case "/api/runners":
			fmt.Fprint(w, `[{"name":"hcc-dev","ssh":"hcc-dev","status":{"target":"server:hcc-dev","running":2,"maxConcurrent":4,
			 "queued":0,"schedules":1,"version":"0.1.5","images":["claude-code"],"killed":false,"lastContact":"`+now(-time.Minute)+`"}}]`)
		case "/api/harnesses":
			fmt.Fprint(w, `[{"name":"review-bot","risk":"medium","description":"reads new pull requests and drafts a review"},{"name":"haiku","risk":"low","description":"writes a haiku about sandboxes"}]`)
		case "/api/harnesses/review-bot":
			fmt.Fprint(w, `{"check":{"valid":true,"risk":"medium","target":"hcc-dev",
			 "reach":{"hosts":[{"host":"api.github.com","ports":[443]}]},
			 "maxCostUSD":2.5,"maxTokens":300000,
			 "explain":["reads pull requests","may post a comment after your approval"],
			 "supervises":[]}}`)
		case "/api/runners/hcc-dev/jobs/j7":
			fmt.Fprint(w, `{"id":"j7","harness":"review-bot","runner":"hcc-dev","state":"waiting","session":true,
			 "created":"`+now(-6*time.Minute)+`","started":"`+now(-5*time.Minute)+`","lastEvent":"`+now(-2*time.Minute)+`"}`)
		case "/api/runners/hcc-dev/jobs/j7/session":
			fmt.Fprint(w, `{"events":[
			 {"seq":1,"at":"`+now(-4*time.Minute)+`","kind":"text","author":"agent","text":"I read the diff. The change looks small and safe."},
			 {"seq":2,"at":"`+now(-3*time.Minute)+`","kind":"tool","author":"agent","text":"https.post to api.github.com - waiting for approval"}]}`)
		case "/api/runners/hcc-dev/jobs/j7/console":
			fmt.Fprint(w, `{"text":"HCC-GUEST-UP kernel=6.1.188 runtime=claude-code\nreading pull request #12\n"}`)
		case "/api/local":
			fmt.Fprint(w, `{"running":false,"state":"stopped"}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	})
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Fprintln(os.Stderr, "phone-shots on http://"+addr)
	if err := srv.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func now(d time.Duration) string {
	return time.Now().Add(d).UTC().Format(time.RFC3339)
}
