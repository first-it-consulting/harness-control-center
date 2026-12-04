package control

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// Schedules live on the runner, which stores the whole harness and never
// asks the Control Center when one fires. So switching a connection off
// pauses, on every runner, the active schedules whose model sits at that
// connection, and switching it on again resumes exactly those - never a
// schedule a person paused themselves. Which ones the Control Center
// paused is kept in paused-by-connection.json next to models.yaml.

// pausedSchedule is one schedule the Control Center paused.
type pausedSchedule struct {
	Runner string `json:"runner"`
	ID     string `json:"id"`
}

// ScheduleSync says what switching connections did to schedules: how
// many were paused and resumed, and the runners that could not be asked.
type ScheduleSync struct {
	Paused  int               `json:"paused"`
	Resumed int               `json:"resumed"`
	Errors  map[string]string `json:"errors,omitempty"`
}

// pausedMu guards the paused-by-connection file.
var pausedMu sync.Mutex

func (s *Server) pausedPath() string {
	return filepath.Join(filepath.Dir(s.cfgPath), "paused-by-connection.json")
}

// loadPaused reads which schedules were paused per connection; a missing
// or unreadable file is none (the worst case is a schedule left paused,
// never one resumed by mistake).
func (s *Server) loadPaused() map[string][]pausedSchedule {
	m := map[string][]pausedSchedule{}
	data, err := os.ReadFile(s.pausedPath())
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("paused schedules unreadable", "err", err)
		}
		return m
	}
	if err := json.Unmarshal(data, &m); err != nil {
		s.log.Warn("paused schedules unreadable", "err", err)
		return map[string][]pausedSchedule{}
	}
	return m
}

func (s *Server) savePaused(m map[string][]pausedSchedule) error {
	for k, v := range m {
		if len(v) == 0 {
			delete(m, k)
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.pausedPath(), data)
}

// switchedConnections compares the catalog before and after a save: the
// connections switched off (or added switched off), and those switched
// on again. A connection that is gone is in neither: its schedules stay
// as they are.
func switchedConnections(before, after *Catalog) (off, on []string) {
	was := map[string]bool{}
	if before != nil {
		for _, p := range before.Providers {
			was[p.Name] = p.Disabled
		}
	}
	for _, p := range after.Providers {
		disabled, known := was[p.Name]
		switch {
		case p.Disabled && (!known || !disabled):
			off = append(off, p.Name)
		case !p.Disabled && known && disabled:
			on = append(on, p.Name)
		}
	}
	return off, on
}

// syncSchedules pauses the schedules of the connections switched off and
// resumes the ones it paused for the connections switched on. It runs
// after the catalog is saved, so scheduleOff already sees the new state.
func (s *Server) syncSchedules(ctx context.Context, off, on []string) ScheduleSync {
	out := ScheduleSync{Errors: map[string]string{}}
	if len(off) == 0 && len(on) == 0 {
		return out
	}
	pausedMu.Lock()
	defer pausedMu.Unlock()
	paused := s.loadPaused()

	var mu sync.Mutex
	if len(off) > 0 {
		views := s.eachRunner(ctx, func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
			scheds, err := c.Schedules(ctx)
			if err != nil {
				return err
			}
			var errs []error
			for _, sc := range scheds {
				if sc.State != runner.ScheduleActive {
					continue
				}
				conn, isOff := s.scheduleOff(sc.Document)
				if !isOff || !slices.Contains(off, conn) {
					continue
				}
				if err := c.ScheduleAction(ctx, sc.ID, "pause"); err != nil {
					errs = append(errs, err)
					continue
				}
				s.log.Info("schedule paused: its connection is switched off", "runner", ref.Name, "schedule", sc.ID, "connection", conn)
				mu.Lock()
				paused[conn] = append(paused[conn], pausedSchedule{Runner: ref.Name, ID: sc.ID})
				out.Paused++
				mu.Unlock()
			}
			return errors.Join(errs...)
		})
		for _, v := range views {
			if v.Error != "" {
				out.Errors[v.Name] = v.Error
			}
		}
	}

	for _, conn := range on {
		var left []pausedSchedule
		for _, p := range paused[conn] {
			resumed, stillOff, err := s.resumePaused(ctx, p)
			switch {
			case err != nil:
				out.Errors[p.Runner] = err.Error()
				left = append(left, p) // try again the next time it is switched on
			case stillOff != "":
				// Its model now sits at another switched-off connection:
				// that one's switch decides.
				paused[stillOff] = append(paused[stillOff], p)
			case resumed:
				out.Resumed++
			}
		}
		paused[conn] = left
	}

	if err := s.savePaused(paused); err != nil {
		s.log.Warn("paused schedules not saved", "err", err)
	}
	if len(out.Errors) == 0 {
		out.Errors = nil
	}
	return out
}

// resumePaused resumes one schedule the Control Center paused, if it is
// still paused: one a person resumed or deleted meanwhile is left alone.
// stillOff names the switched-off connection its model sits at now, if
// any; then it stays paused.
func (s *Server) resumePaused(ctx context.Context, p pausedSchedule) (resumed bool, stillOff string, err error) {
	c, err := s.client(p.Runner)
	if err != nil {
		var nf notFound
		if errors.As(err, &nf) {
			return false, "", nil // the runner is gone, and its schedules with it
		}
		return false, "", err
	}
	rctx, cancel := context.WithTimeout(ctx, runnerTimeout)
	defer cancel()
	sc, err := c.GetSchedule(rctx, p.ID)
	if err != nil {
		var api *runnerd.APIError
		if errors.As(err, &api) && api.Status == http.StatusNotFound {
			return false, "", nil // deleted meanwhile
		}
		return false, "", err
	}
	if sc.State != runner.SchedulePaused {
		return false, "", nil
	}
	if conn, off := s.scheduleOff(sc.Document); off {
		return false, conn, nil
	}
	if err := c.ScheduleAction(rctx, p.ID, "resume"); err != nil {
		return false, "", err
	}
	s.log.Info("schedule resumed: its connection is switched on", "runner", p.Runner, "schedule", p.ID)
	return true, "", nil
}
