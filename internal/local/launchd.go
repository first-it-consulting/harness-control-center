package local

import (
	"context"
	"os"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/launchd"
)

// ServiceLabel names the local runner's launchd agent.
const ServiceLabel = "io.github.first-it-consulting.hcc.runner"

// Service is the local runner as a launchd agent of the user's: it starts
// at login and again if it crashes, as the user, never as root. The
// mechanics live in internal/launchd; this names the runner's program.
type Service struct {
	// Plist is ~/Library/LaunchAgents/<ServiceLabel>.plist.
	Plist string
	// Launchctl runs launchctl (replaceable for tests).
	Launchctl func(ctx context.Context, args ...string) error
	// pause waits between launchctl calls (tests make it instant).
	pause func(time.Duration)
}

// DefaultService is the user's own agent.
func DefaultService() (Service, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Service{}, err
	}
	return Service{Plist: launchd.PlistPath(home, ServiceLabel), Launchctl: launchd.LaunchctlPath}, nil
}

// agent is the launchd agent with the runner's identity; Running, Restart
// and Stop only need that, not the program.
func (s Service) agent() launchd.Agent {
	return launchd.Agent{
		Label:     ServiceLabel,
		Plist:     s.Plist,
		Launchctl: s.Launchctl,
		Pause:     s.pause,
	}
}

// Install writes the agent's definition and (re)starts it if the
// definition changed or restart is set. It reports whether it started
// the runner.
func (s Service) Install(ctx context.Context, exe string, l Layout, restart bool) (bool, error) {
	a := s.agent()
	a.Program = []string{exe, "runner", "serve", "--config", l.Config()}
	a.Log = l.Log()
	return a.Install(ctx, restart)
}

// Program is the hcc the installed agent runs, or "" without one.
func (s Service) Program() string { return s.agent().InstalledProgram() }

// Running reports whether launchd has the agent loaded.
func (s Service) Running(ctx context.Context) bool {
	return s.agent().Running(ctx)
}

// Restart restarts the running agent (after its settings changed).
func (s Service) Restart(ctx context.Context) error {
	return s.agent().Restart(ctx)
}

// Stop unloads the agent and removes its definition, so it does not come
// back at the next login; "hcc local up" starts it again.
func (s Service) Stop(ctx context.Context) error {
	return s.agent().Stop(ctx)
}
