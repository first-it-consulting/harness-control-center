package control

// The desktop side of remote access: switch the listener on and off,
// hand out pairing codes and their QR, and look after the paired
// devices. All of it sits behind the loopback session; the phone never
// sees these routes.

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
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
	if cfg.Listen == "" {
		s.remoteStop()
		return nil
	}
	m, err := remoteTLS(filepath.Dir(s.cfgPath), cfg)
	if err != nil {
		return err
	}
	hosts := append([]string(nil), cfg.Hosts...)
	if ap, err := netip.ParseAddrPort(cfg.Listen); err == nil {
		if ip := ap.Addr().String(); !slices.Contains(hosts, ip) {
			hosts = append(hosts, ip) // the address itself always answers
		}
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
	rl := &remoteListener{hub: s.hub, hosts: hosts, caPEM: m.CAPEM, api: s.remoteAPI(), log: s.log}
	srv := &http.Server{
		Handler:           rl.handler(),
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
	s.lastPairURL, s.lastPairUntil = "", time.Time{}
	s.remoteMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// remoteAPI is what a paired device may call. It starts deliberately
// small; the phone layout asks for more, and each addition is a
// decision, not a default.
func (s *Server) remoteAPI() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		name, _ := r.Context().Value(remoteDeviceKey{}).(string)
		writeJSON(w, http.StatusOK, map[string]string{"name": name})
	})
	return mux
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
	s.remoteMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"listen": r0.Listen, "hosts": r0.Hosts, "certFile": r0.CertFile, "keyFile": r0.KeyFile,
		"running": running, "fingerprint": fp, "ownCA": own, "addr": addr,
	})
}

func (s *Server) remotePut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Listen   string   `json:"listen"`
		Hosts    []string `json:"hosts"`
		CertFile string   `json:"certFile"`
		KeyFile  string   `json:"keyFile"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	next := Remote{Listen: strings.TrimSpace(in.Listen), Hosts: in.Hosts, CertFile: in.CertFile, KeyFile: in.KeyFile}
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
	if err := SaveConfig(s.cfgPath, cfg); err != nil {
		s.cfgMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.cfgMu.Unlock()
	s.mu.Lock()
	s.cfg.Remote = cfg.Remote
	s.mu.Unlock()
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
	s.remoteMu.Lock()
	s.lastPairURL, s.lastPairUntil = url, exp
	s.remoteMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "url": url, "expiresAt": exp})
}

func (s *Server) pairQR(w http.ResponseWriter, r *http.Request) {
	s.remoteMu.Lock()
	url, until := s.lastPairURL, s.lastPairUntil
	s.remoteMu.Unlock()
	if url == "" || time.Now().After(until) {
		http.NotFound(w, r)
		return
	}
	m, err := qr.Encode([]byte(url))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	const scale, quiet = 8, 4
	img, err := qr.PNG(m, scale, quiet)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(img)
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
	}
	if cfg.Listen == "" {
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
	host := ap.Addr().String()
	for _, h := range s.remoteHosts {
		if _, aerr := netip.ParseAddr(h); aerr != nil {
			host = h
			break
		}
	}
	return "https://" + net.JoinHostPort(host, strconv.Itoa(int(ap.Port()))) + "/pair?code="
}
