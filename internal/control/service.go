package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"syscall"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/launchd"
)

// ControlServiceLabel names the Control Center's launchd agent. It is a
// different service from the local runner's, so the two can run side by
// side: one serves the web UI, the other runs the sandboxes.
const ControlServiceLabel = "io.github.first-it-consulting.hcc.control"

// ControlService is the Control Center as a launchd agent of the user's: it
// starts at login and again if it crashes, as the user, never as root, so a
// phone finds it after a reboot. The mechanics live in internal/launchd;
// this names the Control Center's program. It is a macOS thing; on other
// systems InstallService prints how to keep it up instead.
type ControlService struct {
	// Plist is ~/Library/LaunchAgents/<ControlServiceLabel>.plist.
	Plist string
	// Launchctl runs launchctl (replaceable for tests).
	Launchctl func(ctx context.Context, args ...string) error
	// pause waits between launchctl calls (tests make it instant).
	pause func(time.Duration)
}

// DefaultControlService is the user's own agent for the given config dir.
func DefaultControlService(dir string) (ControlService, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return ControlService{}, err
	}
	return ControlService{
		Plist:     launchd.PlistPath(home, ControlServiceLabel),
		Launchctl: launchd.LaunchctlPath,
	}, nil
}

// agent is the launchd agent with the Control Center's identity.
func (c ControlService) agent() launchd.Agent {
	return launchd.Agent{
		Label:     ControlServiceLabel,
		Plist:     c.Plist,
		Launchctl: c.Launchctl,
		Pause:     c.pause,
	}
}

// Install writes the agent's definition (hcc control serve --dir <dir>,
// restarted unless it exits cleanly) and starts it. The log goes beside the
// config.
func (c ControlService) Install(ctx context.Context, exe, dir string) (bool, error) {
	a := c.agent()
	a.Program = []string{exe, "control", "serve", "--dir", dir}
	a.Log = ControlLogPath(dir)
	return a.Install(ctx, true)
}

// Running reports whether launchd has the agent loaded.
func (c ControlService) Running(ctx context.Context) bool {
	return c.agent().Running(ctx)
}

// Uninstall stops the agent and removes its definition, so it does not come
// back at the next login.
func (c ControlService) Uninstall(ctx context.Context) error {
	return c.agent().Stop(ctx)
}

// ControlLogPath is where the launchd agent's output lands.
func ControlLogPath(dir string) string { return dir + "/control.log" }

// SupportsService is true where hcc can install a service for the user; on
// other systems it prints instructions instead.
func SupportsService() bool { return runtime.GOOS == "darwin" }

// ServiceInstructions tells how to keep the Control Center up on this
// system when hcc cannot install a service for you.
func ServiceInstructions(dir string) string {
	switch runtime.GOOS {
	case "darwin":
		return "On this Mac \"hcc control install\" sets it up for you."
	case "windows":
		return "On Windows, run \"hcc control serve\" as a Scheduled Task that" +
			" starts at logon (Task Scheduler > Create Task, \"Run only when user" +
			" is logged on\", trigger \"At log on\")."
	default:
		return fmt.Sprintf(`On Linux, keep it up with a systemd user service:

  mkdir -p ~/.config/systemd/user
  cat > ~/.config/systemd/user/hcc.service <<'EOF'
[Unit]
Description=Harness Control Center
After=network-online.target

[Service]
ExecStart=hcc control serve --dir %s

[Install]
WantedBy=default.target
EOF

  systemctl --user daemon-reload
  systemctl --user enable --now hcc
  loginctl enable-linger   # keep it running when you are logged out`, dir)
	}
}

// IsAddrInUse reports whether the error means the port is already taken.
// A second Control Center standing down cleanly (exit 0) is how the
// terminal "hcc control serve" and the launchd agent share a port: with
// KeepAlive{SuccessfulExit: false}, launchd restarts crashes but leaves a
// clean exit stopped until the next login.
func IsAddrInUse(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == syscall.EADDRINUSE
}

// stayUpService is what the Settings switch needs from the service;
// ControlService is the real one, tests bring their own.
type stayUpService interface {
	Running(context.Context) bool
	Install(ctx context.Context, exe, dir string) (bool, error)
	Uninstall(context.Context) error
}

// serviceState answers what the "start with this Mac" switch shows.
func (s *Server) serviceState(w http.ResponseWriter, r *http.Request) {
	installed := s.stayUpOK && s.stayUp != nil && s.stayUp.Running(r.Context())
	writeJSON(w, http.StatusOK, struct {
		Supported bool `json:"supported"`
		Installed bool `json:"installed"`
	}{s.stayUpOK, installed})
}

// serviceSet flips it: install the agent, or undo the install.
func (s *Server) serviceSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.stayUpOK || s.stayUp == nil {
		writeError(w, http.StatusBadRequest, errors.New("this system keeps services differently; run hcc control install to see how"))
		return
	}
	if req.On {
		exe, err := os.Executable()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if _, err := s.stayUp.Install(r.Context(), exe, s.dir); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	} else if err := s.stayUp.Uninstall(r.Context()); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.serviceState(w, r)
}
