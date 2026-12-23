package control

// The desktop side of remote access: switch the listener on and off,
// hand out pairing codes and their QR, and look after the paired
// devices. All of it sits behind the loopback session; the phone never
// sees these routes.

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/control/qr"
)

// ListenRemote binds addr and wraps it in TLS: the way out of the
// loopback-only world, used only when the user turned remote access on.
func ListenRemote(addr string, tlsConfig *tls.Config) (net.Listener, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return tls.NewListener(l, tlsConfig), nil
}

// saveRemoteDevices writes the device list into control.yaml. It takes
// no lock but cfgMu: a caller may hold the hub's, and cfgMu must stay
// a leaf so the two orders can never cross.
func (s *Server) saveRemoteDevices(devs []Device) error {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	cfg, err := LoadConfig(s.cfgPath)
	if err != nil {
		return err
	}
	cfg.Remote.Devices = devs
	return SaveConfig(s.cfgPath, cfg)
}

// pairBase is the URL prefix a pairing code rides in, built from what
// the listener actually bound and the names it answers to.
func (s *Server) pairBase() string {
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	return s.pairBaseLocked()
}

// remoteApply stops the current listener and starts one for cfg, off
// when cfg has no address. The caller has validated cfg.
func (s *Server) remoteApply(cfg Remote) error {
	// No address, or the switch is off: the listener goes down but the
	// address stays in the config, so turning it back on is one press.
	if cfg.Listen == "" || cfg.Off {
		s.remoteStop()
		return nil
	}
	// The listener answers to the configured names, its own address and
	// this machine's own names; the certificate names the same set, so
	// a phone that trusted the CA once keeps trusting it. An address
	// that cannot become a name is refused, but only when the user
	// brought their own certificate: then the certificate is theirs,
	// its names are theirs, and answering to more Host values than it
	// names adds no risk.
	hosts, herr := effectiveHostsWith(cfg, localNamesOnMac)
	if herr != nil {
		if cfg.CertFile == "" {
			return herr
		}
		hosts = append([]string(nil), cfg.Hosts...)
	}
	m, err := remoteTLS(filepath.Dir(s.cfgPath), cfg, hosts)
	if err != nil {
		return err
	}
	tlsConfig := &tls.Config{Certificates: []tls.Certificate{m.Cert}, MinVersion: tls.VersionTLS12}
	// Bind the new one before the old one goes down, so a bad address
	// or a busy port cannot leave the Control Center unreachable: the
	// listener that worked keeps working and the settings stay as they
	// were. Only a restart on the very same address has to make room
	// first.
	l, err := ListenRemote(cfg.Listen, tlsConfig)
	if err != nil {
		s.remoteMu.Lock()
		same := s.remoteAddr != "" && s.remoteAddr == cfg.Listen
		s.remoteMu.Unlock()
		if !same {
			return fmt.Errorf("listening on %s: %w", cfg.Listen, err)
		}
		s.remoteStop()
		if l, err = ListenRemote(cfg.Listen, tlsConfig); err != nil {
			return fmt.Errorf("listening on %s: %w", cfg.Listen, err)
		}
	} else {
		s.remoteStop()
	}
	rl := &remoteListener{hub: s.hub, hosts: hosts, caPEM: m.CAPEM, api: s.remoteAPI(), dl: http.HandlerFunc(s.results), log: s.log, act: s.activity, anon: newAnonLimiter()}
	srv := &http.Server{
		Handler:           emitRequests(rl.act, rl.anon, rl.handler()),
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	s.remoteMu.Lock()
	s.remoteSrv = srv
	s.remoteAddr = l.Addr().String()
	s.remoteFP = m.Fingerprint
	s.remoteCAPEM = m.CAPEM
	s.remoteHosts = hosts
	s.remoteMu.Unlock()
	s.log.Info("the remote listener is up", "addr", l.Addr().String(), "fingerprint", m.Fingerprint)
	go func() {
		if err := srv.Serve(l); err != nil && err != http.ErrServerClosed {
			s.log.Error("the remote listener stopped", "error", err)
		}
	}()
	return nil
}

func (s *Server) remoteStop() {
	s.remoteMu.Lock()
	srv := s.remoteSrv
	s.remoteSrv = nil
	s.remoteAddr = ""
	s.remoteFP = ""
	s.remoteCAPEM = nil
	s.remoteHosts = nil
	s.remoteMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// remoteRefused is the network listener's no: from a phone you watch
// and steer, you do not change what is allowed - and you do not type
// the Control Center's password. The refusal carries a marker the bare
// page reads: a 403 from here means the phone face, so an unpaired
// visitor is offered pairing, never a password form that could not be
// answered on this listener.
func remoteRefused(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":  "that is a job for your computer: from a phone you watch and steer, you do not change what is allowed",
		"remote": true,
	})
}

// remoteAPI is what a paired device may call: the reads the phone pages
// show and the steering a person does from them. Everything else answers
// 403 - a stolen phone or token can stop and steer, but cannot widen
// what an agent may do or add access. The desktop handlers are reused
// unchanged; the four remote wrappers below narrow what a device may ask.
// remoteGets are the GET routes the listener allows, in one table the mux
// registers from and the tests walk: a route added here is covered by the
// no-secret test without a second list to keep in step with it.
var remoteGets = []struct {
	pattern string
	handle  func(*Server) http.HandlerFunc
}{
	{"/api/me", func(_ *Server) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			name, _ := r.Context().Value(remoteDeviceKey{}).(string)
			writeJSON(w, http.StatusOK, map[string]string{"name": name})
		}
	}},
	{"/api/session", func(s *Server) http.HandlerFunc { return s.session }},
	{"/api/agents", func(s *Server) http.HandlerFunc { return s.agents }},
	{"/api/version", func(s *Server) http.HandlerFunc { return s.version }},
	{"/api/jobs", func(s *Server) http.HandlerFunc { return s.jobs }},
	{"/api/runners", func(s *Server) http.HandlerFunc { return s.runners }},
	{"/api/runners/{runner}", func(s *Server) http.HandlerFunc { return s.oneRunner }},
	{"/api/runners/{runner}/jobs/{id}", func(s *Server) http.HandlerFunc { return s.job }},
	{"/api/runners/{runner}/jobs/{id}/console", func(s *Server) http.HandlerFunc { return s.console }},
	{"/api/runners/{runner}/jobs/{id}/session", func(s *Server) http.HandlerFunc { return s.sessionEvents }},
	{"/api/schedules", func(s *Server) http.HandlerFunc { return s.schedules }},
	{"/api/approvals", func(s *Server) http.HandlerFunc { return s.approvals }},
	{"/api/approvals/decisions", func(s *Server) http.HandlerFunc { return s.decisions }},
	{"/api/harnesses", func(s *Server) http.HandlerFunc { return s.harnesses }},
	{"/api/harnesses/{name}", func(s *Server) http.HandlerFunc { return s.remoteHarnessGet }},
	{"/api/local", func(s *Server) http.HandlerFunc { return s.localState }},
	// The reads the read-only Setup pages show on a paired device: names
	// and addresses, never a secret (credentialsList answers without them)
	// and never a document a device could write.
	{"/api/providers", func(s *Server) http.HandlerFunc { return s.providersGet }},
	{"/api/credentials", func(s *Server) http.HandlerFunc { return s.credentialsList }},
	{"/api/policies", func(s *Server) http.HandlerFunc { return s.policiesGet }},
	{"/api/mcp-servers", func(s *Server) http.HandlerFunc { return s.mcpServersList }},
	// The catalogue is the read-only list of the library: names, versions
	// and which runners carry them. A device reads it; it never writes it.
	{"/api/harness-catalog", func(s *Server) http.HandlerFunc { return s.harnessCatalogGet }},
	// The display preferences are read here so the phone wears the same
	// settings as the computer. Changing them is the computer's job: the
	// catch-all below refuses the write, and a phone that tries is told so.
	{"/api/preferences", func(s *Server) http.HandlerFunc { return s.preferencesGet }},
}

func (s *Server) remoteAPI() http.Handler {
	mux := http.NewServeMux()
	for _, g := range remoteGets {
		mux.HandleFunc("GET "+g.pattern, g.handle(s))
	}
	// Steering: messages, endings, cancels, approvals, schedules, kill,
	// resume. A device may stop and start what is stopped: Resume-all is
	// the exact inverse of kill-all, and resumes nothing a hand pause left
	// alone.
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/messages", s.sendMessage)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/end", s.endSession)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/cancel", s.cancel)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/revoke-approve", s.revokeApprove)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/download", s.download)
	mux.HandleFunc("POST /api/runners/{runner}/approvals/{id}", s.decide)
	mux.HandleFunc("POST /api/runners/{runner}/schedules/{id}/{action}", s.scheduleAction)
	mux.HandleFunc("POST /api/kill", s.killAll)
	mux.HandleFunc("POST /api/resume", s.resumeAll)
	mux.HandleFunc("POST /api/runners/{runner}/kill", s.killRunner)
	mux.HandleFunc("POST /api/runners/{runner}/resume", s.resumeRunner)
	// Explaining is read-only; starting takes a name, never a document.
	// POST /api/check is deliberately NOT registered: it would hand the
	// Control Center any document the phone sends to parse, and no phone
	// page needs it - GET /api/harnesses/{name} carries the check.
	mux.HandleFunc("POST /api/runs", s.remoteRun)
	// Password sign-in is this computer's own door: a phone pairs, it
	// never types a password. These three answer 403 here even though
	// the loopback server serves them; naming them (rather than leaving
	// it to the catch-all) keeps the decision on the record.
	mux.HandleFunc("POST /api/signin", remoteRefused)
	mux.HandleFunc("GET /api/signin/state", remoteRefused)
	mux.HandleFunc("POST /api/password", remoteRefused)
	// Devices: names and times, and each device's own removal.
	mux.HandleFunc("GET /api/devices", s.remoteDevicesGet)
	mux.HandleFunc("DELETE /api/devices/{name}", s.remoteDeviceDelete)
	// Everything else stays on the computer that owns these decisions.
	mux.HandleFunc("/", remoteRefused)
	// Record the matched pattern on the statusWriter: the remote listener hands
	// this mux a context copy, so r.Pattern set here would not reach the outer
	// activity middleware. (A no-op when nothing is being logged.)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		if sw, ok := w.(*statusWriter); ok {
			sw.pattern, sw.req = r.Pattern, r
		}
	})
}

// remoteRun starts a saved harness by name: the Control Center loads the
// stored file from the library itself, so a device can run exactly what
// the library holds and cannot hand the server a document to parse.
// remoteHarnessGet answers with the check only. The desktop editor gets
// the stored YAML and edits it; a phone page shows what the harness
// allows, never the document itself - the YAML carries the prompt, the
// model and the names of the secrets, and none of that belongs on a
// device that can be left on a train.
func (s *Server) remoteHarnessGet(w http.ResponseWriter, r *http.Request) {
	data, err := s.lib.Get(r.PathValue("name"))
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"check": s.checkDoc(string(data))})
}

func (s *Server) remoteRun(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string `json:"name"`
		Runner    string `json:"runner"`
		Confirmed bool   `json:"confirmed"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxPairBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected a JSON object with a harness name, a runner and a confirmation"})
		return
	}
	if !in.Confirmed {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirm that you reviewed what this harness may do"})
		return
	}
	data, err := s.lib.Get(in.Name)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no saved harness called " + in.Name})
		return
	}
	// The gates below judge what a run would do, so the document is
	// resolved first - and the resolved document is what the run gets.
	resolved, err := s.resolveMCP(data)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// The phone UI refuses these two, and the server refuses them too:
	// a stolen phone must not turn one watched run into an unattended
	// schedule or a whole supervised agent list.
	chk, h := checkHarness(string(resolved))
	if chk.Trigger != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "that is a job for your computer: a harness that runs on its own is started from a schedule you add there"})
		return
	}
	if h != nil && h.Spec.Supervise != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "that is a job for your computer: a supervisor starts its whole agent list, and you confirm that list there"})
		return
	}
	body, err := json.Marshal(map[string]any{"runner": in.Runner, "yaml": string(resolved), "confirmed": true})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not prepare the run"})
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.run(w, r)
}

// remoteDeviceView is what another device may learn about a device:
// never a token hash, never an address.
type remoteDeviceView struct {
	Name     string    `json:"name"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"lastSeen,omitempty"`
}

func (s *Server) remoteDevicesGet(w http.ResponseWriter, _ *http.Request) {
	out := make([]remoteDeviceView, 0)
	for _, d := range s.hub.list() {
		out = append(out, remoteDeviceView{Name: d.Name, Created: d.Created, LastSeen: d.LastSeen})
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

// remoteDeviceDelete lets a device unpair itself; removing another one
// is an act for the computer that owns the pairing.
func (s *Server) remoteDeviceDelete(w http.ResponseWriter, r *http.Request) {
	name, _ := r.Context().Value(remoteDeviceKey{}).(string)
	if want := r.PathValue("name"); want != name {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "a device can remove itself; removing others is done on your computer"})
		return
	}
	hash, _ := r.Context().Value(remoteDeviceHashKey{}).(string)
	if err := s.hub.removeByHash(hash); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": "removed"})
}

func (s *Server) remoteGet(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	r0 := s.cfg.Remote
	s.mu.Unlock()
	s.remoteMu.Lock()
	running := s.remoteAddr != ""
	fp := s.remoteFP
	own := len(s.remoteCAPEM) > 0
	addr := s.remoteAddr
	hosts := append([]string(nil), s.remoteHosts...)
	s.remoteMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"listen": r0.Listen, "hosts": r0.Hosts, "certFile": r0.CertFile, "keyFile": r0.KeyFile,
		"off":     r0.Off,
		"running": running, "fingerprint": fp, "ownCA": own, "addr": addr,
		// The machine's own address, so the remote form's Host picker can
		// default to the one a phone reaches this Mac on.
		"localIP": localIP(),
		// What the listener actually answers to (and the self-made
		// certificate names): typed names, the address, the machine's
		// own names. The page shows it, so nothing answers unseen.
		"effectiveHosts": hosts,
	})
}

func (s *Server) remotePut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Listen   string   `json:"listen"`
		Hosts    []string `json:"hosts"`
		CertFile string   `json:"certFile"`
		KeyFile  string   `json:"keyFile"`
		Off      bool     `json:"off"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	next := Remote{Listen: strings.TrimSpace(in.Listen), Hosts: in.Hosts, CertFile: in.CertFile, KeyFile: in.KeyFile, Off: in.Off}
	if err := next.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.remoteApply(next); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// The device list in the file is always current (every membership
	// change saves through the same lock), so the settings write keeps
	// whatever the file holds and touches only the four settings.
	s.cfgMu.Lock()
	cfg, err := LoadConfig(s.cfgPath)
	if err != nil {
		s.cfgMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	cfg.Remote.Listen, cfg.Remote.Hosts = next.Listen, next.Hosts
	cfg.Remote.CertFile, cfg.Remote.KeyFile = next.CertFile, next.KeyFile
	cfg.Remote.Off = next.Off
	if err := SaveConfig(s.cfgPath, cfg); err != nil {
		s.cfgMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.cfgMu.Unlock()
	s.mu.Lock()
	s.cfg.Remote = cfg.Remote
	s.mu.Unlock()
	s.recordSettings("remote")
	s.remoteGet(w, nil)
}

func (s *Server) paircode(w http.ResponseWriter, _ *http.Request) {
	s.remoteMu.Lock()
	running := s.remoteAddr != ""
	s.remoteMu.Unlock()
	if !running {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "remote access is off; turn it on first"})
		return
	}
	code, url, err := s.hub.newPairCode()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	exp := time.Now().Add(pairCodeTTL)
	// The page draws the code itself: an <img> request carries no
	// session header, so a PNG route would 401 in the browser. The
	// matrix travels in this response, which the page fetches with its
	// session header, and nothing leaves the loopback that could be
	// fetched by a request that cannot prove the session.
	m, err := qr.Encode([]byte(url))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "url": url, "expiresAt": exp, "qr": m.Rows()})
}

func (s *Server) remoteCA(w http.ResponseWriter, r *http.Request) {
	s.remoteMu.Lock()
	ca := s.remoteCAPEM
	s.remoteMu.Unlock()
	if len(ca) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="hcc-remote-ca.pem"`)
	_, _ = w.Write(ca)
}

func (s *Server) devicesGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"devices": s.hub.list()})
}

func (s *Server) deviceDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.hub.remove(r.PathValue("name")); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.recordPairing(r.PathValue("name"), false)
	writeJSON(w, http.StatusOK, map[string]string{"ok": "removed"})
}

// StartRemote brings the listener up for serve: the config's settings,
// with an optional --remote override. Nothing is saved: the flag is a
// one-off, the Settings section is what persists.
func (s *Server) StartRemote(override string) error {
	s.mu.Lock()
	cfg := s.cfg.Remote
	s.mu.Unlock()
	if override != "" {
		cfg.Listen = override
		cfg.Off = false
	}
	if cfg.Listen == "" || cfg.Off {
		return nil
	}
	if len(cfg.Hosts) == 0 {
		if ap, err := netip.ParseAddrPort(cfg.Listen); err == nil {
			cfg.Hosts = []string{ap.Addr().String()}
		} else {
			return fmt.Errorf("--remote wants an IP and port, e.g. 192.168.1.10:7443")
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	return s.remoteApply(cfg)
}

// RemoteInfo is the pairing address and CA fingerprint to print at
// startup; url is "" while the listener is off.
func (s *Server) RemoteInfo() (url, fingerprint string) {
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	if s.remoteAddr == "" {
		return "", ""
	}
	return strings.TrimSuffix(s.pairBaseLocked(), "?code="), s.remoteFP
}

func (s *Server) pairBaseLocked() string {
	if s.remoteAddr == "" {
		return "https://remote-not-running/pair?code="
	}
	ap, err := netip.ParseAddrPort(s.remoteAddr)
	if err != nil {
		return "https://" + s.remoteAddr + "/pair?code="
	}
	// The LISTENER'S ADDRESS, never a name: the phone has to resolve
	// the name itself, and a .fritz.box or mDNS name is exactly what
	// many phones cannot (found by a real iPhone test: the Mac opened
	// the QR's URL, the phone got "server can't be found"). The address
	// is always on the certificate (effectiveHosts adds the listen
	// address, newServerCert gives every address an IP SAN), so the QR
	// works wherever a name would not. The names stay in the page as
	// the "if your phone knows this machine by name" alternatives.
	return "https://" + net.JoinHostPort(ap.Addr().String(), strconv.Itoa(int(ap.Port()))) + "/pair?code="
}
