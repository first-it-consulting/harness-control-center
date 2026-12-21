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
	// API answers with: only the runners that can (vz today) carry a
	// builder.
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
	HarnessUpdateReady    = "ready"
	HarnessUpdateFailed   = "failed"
)

// HarnessUpdate is one image's update in flight or its last result: what
// the runner's status reports and the runner page shows.
type HarnessUpdate struct {
	State  string    `json:"state"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

// HarnessBuilder builds (or rolls back to) the image at a version and
// returns the manifest entries the image then carries. It is wired only
// on runners that can update over their API (vz today); the version and
// the integrity it receives are already validated.
type HarnessBuilder func(image, version, integrity string, rollback bool) ([]HarnessVersion, error)

// StartHarnessUpdate begins an update (or a rollback) of an image in the
// background: the image wears "building" until the builder answers, then
// "ready" with the version it landed or "failed" with the reason. A
// runner without a builder, an unknown image, a second update while one
// is building and a value that is not a version or an integrity are all
// refused before anything runs.
func (r *Runner) StartHarnessUpdate(image, version, integrity string, rollback bool) error {
	if r.cfg.HarnessBuilder == nil {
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
	if st, ok := r.updates[image]; ok && st.State == HarnessUpdateBuilding {
		r.updateMu.Unlock()
		return fmt.Errorf("%w for %q", ErrAlreadyBuilding, image)
	}
	r.updates[image] = HarnessUpdate{State: HarnessUpdateBuilding, At: time.Now()}
	r.updateMu.Unlock()
	go func() {
		entries, err := r.cfg.HarnessBuilder(image, version, integrity, rollback)
		r.updateMu.Lock()
		defer r.updateMu.Unlock()
		if err != nil {
			r.updates[image] = HarnessUpdate{State: HarnessUpdateFailed, Detail: err.Error(), At: time.Now()}
			return
		}
		r.updates[image] = HarnessUpdate{State: HarnessUpdateReady, Detail: version, At: time.Now()}
		// The next job sees the manifest the new image carries; the jobs
		// already running keep the version they were submitted with.
		r.harnessMu.Lock()
		if r.cfg.Harnesses == nil {
			r.cfg.Harnesses = map[string][]HarnessVersion{}
		}
		r.cfg.Harnesses[image] = entries
		r.harnessMu.Unlock()
	}()
	return nil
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
