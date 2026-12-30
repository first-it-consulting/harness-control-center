package control

// The remote listener's HTTP face (ADR-0024): https only, only the
// addresses it was named with, pairing without any session, a device
// token for everything else - and no login page, ever: the link token
// stays a loopback thing.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// remoteDeviceKey carries the paired device's name into handlers.
type remoteDeviceKey struct{}

type remoteListener struct {
	hub   *remoteHub
	hosts []string // Host values answered to, without ports
	caPEM []byte   // our own CA for download, nil when the user brought theirs
	api   http.Handler
	dl    http.Handler // GET /download/{ticket}: the ticket is the right
	log   *slog.Logger
	act   *activity.Stream // the owner's activity stream; device actions land in it
	anon  *anonLimiter     // caps anonymous lines on this face on its own
}

// appFiles are the app's own files, served to paired devices under fixed
// names: the page and every module it imports. Never a path from the
// request, and nothing else of the web directory travels.
var appFiles = []struct{ path, name, ctype string }{
	{"/", "index.html", "text/html; charset=utf-8"},
	{"/app.js", "app.js", "text/javascript; charset=utf-8"},
	{"/theme.js", "theme.js", "text/javascript; charset=utf-8"},
	{"/icons.js", "icons.js", "text/javascript; charset=utf-8"},
	{"/components.js", "components.js", "text/javascript; charset=utf-8"},
	{"/runconfirm.js", "runconfirm.js", "text/javascript; charset=utf-8"},
	{"/pickers.js", "pickers.js", "text/javascript; charset=utf-8"},
	{"/sessions.js", "sessions.js", "text/javascript; charset=utf-8"},
	{"/slots.js", "slots.js", "text/javascript; charset=utf-8"},
	{"/ask.js", "ask.js", "text/javascript; charset=utf-8"},
	{"/shell.js", "shell.js", "text/javascript; charset=utf-8"},
	{"/signin.js", "signin.js", "text/javascript; charset=utf-8"},
	{"/states.js", "states.js", "text/javascript; charset=utf-8"},
	{"/runners.js", "runners.js", "text/javascript; charset=utf-8"},
	{"/router.js", "router.js", "text/javascript; charset=utf-8"},
	{"/activity.js", "activity.js", "text/javascript; charset=utf-8"},
	{"/dashboard.js", "dashboard.js", "text/javascript; charset=utf-8"},
	{"/agents.js", "agents.js", "text/javascript; charset=utf-8"},
	{"/home.js", "home.js", "text/javascript; charset=utf-8"},
	{"/local.js", "local.js", "text/javascript; charset=utf-8"},
	{"/credentials.js", "credentials.js", "text/javascript; charset=utf-8"},
	{"/settings.js", "settings.js", "text/javascript; charset=utf-8"},
	{"/devices.js", "devices.js", "text/javascript; charset=utf-8"},
	{"/schedules.js", "schedules.js", "text/javascript; charset=utf-8"},
	{"/runs.js", "runs.js", "text/javascript; charset=utf-8"},
	{"/models.js", "models.js", "text/javascript; charset=utf-8"},
	{"/mcp-servers.js", "mcp-servers.js", "text/javascript; charset=utf-8"},
	{"/harnesses.js", "harnesses.js", "text/javascript; charset=utf-8"},
	{"/network.js", "network.js", "text/javascript; charset=utf-8"},
	{"/tools.js", "tools.js", "text/javascript; charset=utf-8"},
	{"/notice.js", "notice.js", "text/javascript; charset=utf-8"},
	{"/notify.js", "notify.js", "text/javascript; charset=utf-8"},
	{"/session.js", "session.js", "text/javascript; charset=utf-8"},
	{"/markdown.js", "markdown.js", "text/javascript; charset=utf-8"},
	{"/harness-form.js", "harness-form.js", "text/javascript; charset=utf-8"},
	{"/toolcache.js", "toolcache.js", "text/javascript; charset=utf-8"},
	{"/format.js", "format.js", "text/javascript; charset=utf-8"},
	{"/levels.js", "levels.js", "text/javascript; charset=utf-8"},
	{"/validate.js", "validate.js", "text/javascript; charset=utf-8"},
	{"/numbox.js", "numbox.js", "text/javascript; charset=utf-8"},
	{"/textrules.js", "textrules.js", "text/javascript; charset=utf-8"},
	{"/prefs.js", "prefs.js", "text/javascript; charset=utf-8"},
	{"/preferences.js", "preferences.js", "text/javascript; charset=utf-8"},
	{"/agent.js", "agent.js", "text/javascript; charset=utf-8"},
	{"/streamrows.js", "streamrows.js", "text/javascript; charset=utf-8"},
	{"/hosterrors.js", "hosterrors.js", "text/javascript; charset=utf-8"},
	{"/icon.svg", "icon.svg", "image/svg+xml"},
	{"/eye.svg", "eye.svg", "image/svg+xml"},
	{"/eye-off.svg", "eye-off.svg", "image/svg+xml"},
	{"/manifest.webmanifest", "manifest.webmanifest", "application/manifest+json"},
	{"/icon-192.png", "icon-192.png", "image/png"},
	{"/icon-512.png", "icon-512.png", "image/png"},
}

func (rl *remoteListener) handler() http.Handler {
	mux := http.NewServeMux()
	// The pairing page and the two files it links. Nothing else of the
	// web directory travels over the remote listener.
	mux.HandleFunc("GET /pair", rl.static("pair.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /style.css", rl.static("style.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /pair.js", rl.static("pair.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("POST /api/pair", rl.pair)
	mux.HandleFunc("GET /ca.pem", rl.ca)
	for _, f := range appFiles {
		pat := "GET " + f.path
		if f.path == "/" {
			pat = "GET /{$}" // only the root: "/api/anything" must not land on the page
		}
		mux.HandleFunc(pat, rl.static(f.name, f.ctype))
	}
	if rl.dl != nil {
		// A download link cannot carry a header, so the single-use
		// ticket in it is the whole right - exactly as on loopback.
		mux.Handle("GET /download/{ticket}", rl.dl)
	}
	mux.HandleFunc("/", rl.device)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "this address speaks https only"})
			return
		}
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if !slices.Contains(rl.hosts, host) {
			writeJSON(w, http.StatusMisdirectedRequest, map[string]string{"error": "this address does not answer to that name"})
			return
		}
		securityHeaders(w.Header())
		if r.Method != http.MethodGet && r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "https://"+r.Host {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request refused"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// pairRequest is a pairing body: both fields, strings only, nothing else.
type pairRequest struct {
	code string
	name string
}

const maxPairBody = 4096

func parsePairRequest(r io.Reader) (pairRequest, error) {
	dec := json.NewDecoder(io.LimitReader(r, maxPairBody))
	dec.DisallowUnknownFields()
	var in struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if err := dec.Decode(&in); err != nil {
		return pairRequest{}, errors.New("expected a JSON object with a code and a name")
	}
	if in.Code == "" || in.Name == "" {
		return pairRequest{}, errors.New("a pairing code and a device name are both needed")
	}
	return pairRequest{code: in.Code, name: in.Name}, nil
}

func (rl *remoteListener) pair(w http.ResponseWriter, r *http.Request) {
	pr, err := parsePairRequest(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	token, err := rl.hub.pair(ip, pr.code, pr.name)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "try again") {
			status = http.StatusTooManyRequests
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if rl.act != nil {
		rl.act.Add(activity.PairedEvent(pr.name))
		setTold(w)
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// device is everything else: a paired device token or nothing.
func (rl *remoteListener) device(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		token := r.Header.Get(sessionHeader)
		if rl.hub.blocked(ip) {
			// The address earned its block with bad tokens; a good
			// token waits it out too, so the block means something.
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts from this address; try again later"})
			return
		}
		name, ok := rl.hub.check(token)
		if !ok {
			rl.hub.badToken(ip)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "this device is not paired any more: open /pair and enter a new code"})
			return
		}
		if rl.api == nil {
			http.NotFound(w, r)
			return
		}
		// The actor is this paired device, by name (the one piece of remote
		// text we keep, neutralised).
		setWho(w, "device:"+safetext.LogField(name))
		rl.api.ServeHTTP(w, r.WithContext(withRemoteDevice(r.Context(), name, hashToken(token))))
		return
	}
	http.NotFound(w, r)
}

func (rl *remoteListener) ca(w http.ResponseWriter, r *http.Request) {
	if len(rl.caPEM) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="hcc-remote-ca.pem"`)
	_, _ = w.Write(rl.caPEM)
}

// static serves one embedded web file by a fixed name: never a path
// from the request.
func (rl *remoteListener) static(name, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		sub, err := fs.Sub(webFS, "web")
		if err != nil {
			http.Error(w, "the web files are missing", http.StatusInternalServerError)
			return
		}
		data, err := fs.ReadFile(sub, name)
		if err != nil {
			http.Error(w, "the web files are missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", ctype)
		_, _ = w.Write(data)
	}
}

// withRemoteDevice tells the device API which paired device is asking:
// its name for display, and its token hash so "remove this device" can
// unpair exactly this one even when two phones carry the same name.
func withRemoteDevice(ctx context.Context, name, hash string) context.Context {
	ctx = context.WithValue(ctx, remoteDeviceKey{}, name)
	return context.WithValue(ctx, remoteDeviceHashKey{}, hash)
}

// remoteDeviceHashKey carries the calling device's token hash.
type remoteDeviceHashKey struct{}
