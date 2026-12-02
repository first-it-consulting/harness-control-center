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
	"strings"
)

// remoteDeviceKey carries the paired device's name into handlers.
type remoteDeviceKey struct{}

type remoteListener struct {
	hub   *remoteHub
	hosts []string // Host values answered to, without ports
	caPEM []byte   // our own CA for download, nil when the user brought theirs
	api   http.Handler
	log   *slog.Logger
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
		if !slicesContains(rl.hosts, host) {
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

func slicesContains(list []string, x string) bool {
	for _, v := range list {
		if v == x {
			return true
		}
	}
	return false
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
		rl.api.ServeHTTP(w, r.WithContext(withRemoteDevice(r.Context(), name)))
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

// withRemoteDevice tells the device API which paired device is asking.
func withRemoteDevice(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, remoteDeviceKey{}, name)
}
