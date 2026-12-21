package runner

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// The errors the update door answers with: a runner without a builder,
// an image it does not carry, a second update while one is building, and
// the two values that never reach a shell unvalidated.
var (
	// ErrNoHarnessBuilder is what a runner that cannot update over its
	// API answers with: only the runners that can (vz today) carry one.
	ErrNoHarnessBuilder = errors.New("runner: this runner does not update over its API")
	ErrUnknownImage     = errors.New("runner: unknown image")
	ErrAlreadyBuilding  = errors.New("runner: an update is already building")
	ErrBadVersion       = errors.New("runner: not a version")
	ErrBadIntegrity     = errors.New("runner: not an integrity")
)

// The two values that reach the build script are validated here as
// strictly as they can be: a version is semver and nothing else, an
// integrity is an npm sha512 and nothing else. Free text never reaches a
// shell, on this runner or on the one behind ssh.
var (
	SemverRe    = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*)?(?:\+[0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*)?$`)
	IntegrityRe = regexp.MustCompile(`^sha512-[A-Za-z0-9+/]{86}==$`)
)

// The states an image's update wears while it runs and after.
const (
	HarnessUpdateBuilding = "building"
	HarnessUpdateWaiting  = "waiting"
	HarnessUpdateReady    = "ready"
	HarnessUpdateFailed   = "failed"
)

// updatePoll is how often the swap looks for the last job that still
// boots from the image it swaps.
const updatePoll = 100 * time.Millisecond

// HarnessUpdate is one image's update in flight or its last result: what
// the runner's status reports and the runner page shows.
type HarnessUpdate struct {
	State  string    `json:"state"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

// HarnessBuilder builds the image at a version into a staging directory
// and returns the manifest entries the new image carries and where they
// are. It is wired only on runners that can update over their API (vz
// today); the version and the integrity it receives are already
// validated. The swap is a separate step (HarnessSwap) so the runner can
// hold it until no job boots from the image any more.
type HarnessBuilder func(image, version, integrity string, rollback bool) (entries []HarnessVersion, staging string, err error)

// HarnessSwap puts the staged image in place of the live one.
type HarnessSwap func(staging, image string) error

// notify hands one state change to the events channel when a runner
// carries one: tests read the states off a channel instead of polling.
func (r *Runner) notify(st HarnessUpdate) {
	if r.cfg.HarnessUpdateEvents == nil {
		return
	}
	r.cfg.HarnessUpdateEvents <- st
}

// StartHarnessUpdate begins an update (or a rollback) of an image in the
// background: the image wears "building" while the builder runs, "waiting"
// while jobs still boot from it, then "ready" with the version it landed
// or "failed" with the reason. The swap itself happens only when no job
// uses the image, and new jobs for it are held (queued) across the swap.
// A runner without a builder, an unknown image, a second update while one
// is building and a value that is not a version or an integrity are all
// refused before anything runs.
func (r *Runner) StartHarnessUpdate(image, version, integrity string, rollback bool) error {
	if r.cfg.HarnessBuilder == nil || r.cfg.HarnessSwap == nil {
		return ErrNoHarnessBuilder
	}
	if !slices.Contains(r.cfg.Images, image) {
		return fmt.Errorf("%w %q", ErrUnknownImage, image)
	}
	if !SemverRe.MatchString(version) {
		return fmt.Errorf("%w %q", ErrBadVersion, version)
	}
	if !IntegrityRe.MatchString(integrity) {
		return fmt.Errorf("%w %q", ErrBadIntegrity, integrity)
	}
	r.updateMu.Lock()
	if st, ok := r.updates[image]; ok && (st.State == HarnessUpdateBuilding || st.State == HarnessUpdateWaiting) {
		r.updateMu.Unlock()
		return fmt.Errorf("%w for %q", ErrAlreadyBuilding, image)
	}
	st := HarnessUpdate{State: HarnessUpdateBuilding, At: time.Now()}
	r.updates[image] = st
	r.updateMu.Unlock()
	r.notify(st)
	go func() {
		entries, staging, err := r.cfg.HarnessBuilder(image, version, integrity, rollback)
		r.updateMu.Lock()
		if err != nil {
			st := HarnessUpdate{State: HarnessUpdateFailed, Detail: err.Error(), At: time.Now()}
			r.updates[image] = st
			r.updateMu.Unlock()
			r.notify(st)
			return
		}
		r.updateMu.Unlock()
		// The build ran alongside the jobs; the swap waits for them. The
		// hold goes on before the wait, so a job that starts in the gap
		// between the last check and the swap is held like the rest.
		r.swapMu.Lock()
		r.swapping[image] = true
		r.swapMu.Unlock()
		for n := r.jobsUsingImage(image); n > 0; n = r.jobsUsingImage(image) {
			st := HarnessUpdate{State: HarnessUpdateWaiting, Detail: fmt.Sprintf("waits for %d running jobs", n), At: time.Now()}
			r.updateMu.Lock()
			r.updates[image] = st
			r.updateMu.Unlock()
			r.notify(st)
			time.Sleep(updatePoll)
		}
		r.swapMu.Lock()
		r.swapping[image] = true
		r.swapMu.Unlock()
		serr := r.cfg.HarnessSwap(staging, image)
		r.swapMu.Lock()
		r.swapping[image] = false
		r.swapMu.Unlock()
		r.updateMu.Lock()
		if serr != nil {
			st := HarnessUpdate{State: HarnessUpdateFailed, Detail: serr.Error(), At: time.Now()}
			r.updates[image] = st
			r.updateMu.Unlock()
			r.notify(st)
			return
		}
		st := HarnessUpdate{State: HarnessUpdateReady, Detail: version, At: time.Now()}
		r.updates[image] = st
		// The next job sees the manifest the new image carries; the jobs
		// already running keep the version they were submitted with.
		r.harnessMu.Lock()
		if r.cfg.Harnesses == nil {
			r.cfg.Harnesses = map[string][]HarnessVersion{}
		}
		r.cfg.Harnesses[image] = entries
		r.harnessMu.Unlock()
		r.updateMu.Unlock()
		r.notify(st)
		r.dispatch() // the jobs held across the swap may start now
	}()
	return nil
}

// jobsUsingImage counts the jobs that boot from an image and are not
// finished with it: provisioning or running.
func (r *Runner) jobsUsingImage(image string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, j := range r.jobs {
		if (j.State == StateProvisioning || j.State == StateRunning) && j.spec.Image == image {
			n++
		}
	}
	return n
}

// imageSwapping reports whether an image is in the few ms of its swap.
func (r *Runner) imageSwapping(image string) bool {
	r.swapMu.Lock()
	defer r.swapMu.Unlock()
	return r.swapping[image]
}

// harnessUpdates returns a copy of the update states for the status.
func (r *Runner) harnessUpdates() map[string]HarnessUpdate {
	r.updateMu.RLock()
	defer r.updateMu.RUnlock()
	if len(r.updates) == 0 {
		return nil
	}
	out := make(map[string]HarnessUpdate, len(r.updates))
	for k, v := range r.updates {
		out[k] = v
	}
	return out
}
