package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// The errors the update door answers with: a runner without a builder,
// an image it does not carry, a second update while one is building, a
// delete that is removing the image, an image a job still boots from, and
// the two values that never reach a shell unvalidated.
var (
	// ErrNoHarnessBuilder is what a runner that cannot update over its
	// API answers with: only the runners that can (vz today) carry one.
	ErrNoHarnessBuilder = errors.New("runner: this runner does not update over its API")
	ErrUnknownImage     = errors.New("runner: unknown image")
	ErrAlreadyBuilding  = errors.New("runner: an update is already building")
	// ErrAlreadyDeleting is what an update answers while a delete is
	// removing the image, and a second delete while the first runs: the two
	// touch the same directory.
	ErrAlreadyDeleting = errors.New("runner: a delete is removing this image")
	// ErrImageInUse is what a delete answers while a job boots the image or
	// its lease is still running: the delete would pull the directory out
	// from under the VM.
	ErrImageInUse   = errors.New("runner: a job is still using this image")
	ErrBadVersion   = errors.New("runner: not a version")
	ErrBadIntegrity = errors.New("runner: not an integrity")
)

// UpdateBuildError is a build failure whose raw output the runner keeps:
// the mapped sentence is what the state, the event log and the readers
// wear, and the raw tail only the runner's own log.
type UpdateBuildError struct {
	Mapped string
	Raw    string
}

func (e *UpdateBuildError) Error() string { return e.Mapped }

// The values that reach the build script are validated here as strictly as
// they can be: a version is semver and nothing else, an integrity is an npm
// sha512 and nothing else, an image is a name and nothing else - it reaches
// a path on the host. Free text never reaches a shell, on this runner or on
// the one behind ssh.
var (
	SemverRe    = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*)?(?:\+[0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*)?$`)
	IntegrityRe = regexp.MustCompile(`^sha512-[A-Za-z0-9+/]{86}==$`)
	ImageRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

// The states an image's update wears while it runs and after.
const (
	HarnessUpdateBuilding = "building"
	HarnessUpdateWaiting  = "waiting"
	HarnessUpdateReady    = "ready"
	HarnessUpdateFailed   = "failed"
	// HarnessUpdateDeleted is not an update's end but the update log's:
	// the line a delete of a kept image leaves behind.
	HarnessUpdateDeleted = "deleted"
)

// updatePoll is how often the swap looks for the last job that still
// boots from the image it swaps.
const updatePoll = 100 * time.Millisecond

// How long an image's hold lasts. A hold is a lease, not a lock: the
// Control Center renews it while it waits for the jobs, and a Control
// Center that died mid-update must not queue an image's jobs for ever.
const (
	// DefaultImageHoldTTL is what a hold lasts when nobody says.
	DefaultImageHoldTTL = 15 * time.Minute
	// MaxImageHoldTTL bounds what a caller may ask a hold to last.
	MaxImageHoldTTL = 30 * time.Minute
)

// maxUpdateEvents is how many finished updates a runner keeps in its event
// log, oldest dropped first. It is a recent history for the runner page,
// not an archive.
const maxUpdateEvents = 50

// HarnessUpdate is one image's update in flight or its last result: what
// the runner's status reports and the runner page shows.
type HarnessUpdate struct {
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	// Phase is what a running build says it is doing ("fetching …",
	// "building in …"): the state wears it while the build runs, so a
	// stalled build says where it stalled.
	Phase string `json:"phase,omitempty"`
	// Cached is the build's last "cache: N of M packages already
	// downloaded" line. A failed update keeps it: how much was already
	// fetched is what decides whether a retry is worth it.
	Cached string    `json:"cached,omitempty"`
	At     time.Time `json:"at"`
}

// cachePhasePrefix is the build's cache line, as build-in-container.sh
// writes it after the "== " the phase parser strips.
const cachePhasePrefix = "cache: "

// failedUpdate is the state an update ends in failure: the reason, and the
// cache count the build had reached before it broke.
func failedUpdate(prev HarnessUpdate, reason string) HarnessUpdate {
	return HarnessUpdate{State: HarnessUpdateFailed, Detail: reason, Cached: prev.Cached, At: time.Now()}
}

// KeptImage is one image a runner keeps on disk for a harness: the live one
// jobs boot from, and the previous one a rollback needs. The version is the
// image's own manifest's, the built-at the moment its directory was written
// and the size the bytes its files hold: the page shows all three, and a
// delete names the version and reports the space it freed.
type KeptImage struct {
	Version string    `json:"version"`
	BuiltAt time.Time `json:"builtAt"`
	// Size is left out when the directory holds no regular files (an image
	// of symlinks reports nothing), so no view can show a zero as a size.
	Size    int64 `json:"size,omitempty"`
	Current bool  `json:"current"`
}

// HarnessUpdateEvent is one finished update in the runner's event log: who
// started it, when, from which version to which, and the result. It is
// written when the update ends (ready or failed), never when it starts, so
// the log holds no update that is still running.
type HarnessUpdateEvent struct {
	At       time.Time `json:"at"`
	By       string    `json:"by,omitempty"`
	Image    string    `json:"image"`
	From     string    `json:"from,omitempty"`
	To       string    `json:"to"`
	State    string    `json:"state"`
	Reason   string    `json:"reason,omitempty"`
	Rollback bool      `json:"rollback,omitempty"`
}

// ImageHold is what a runner answers about an image's hold: whether new
// jobs for it queue, how many jobs still boot from it, and how long the
// lease lasts (a hold with no lease never ends on its own).
type ImageHold struct {
	Held  bool      `json:"held"`
	Jobs  int       `json:"jobs"`
	Since time.Time `json:"since,omitzero"`
	Until time.Time `json:"until,omitzero"`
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
//
// by names the session or operator that asked for the update, as the
// request carried it; "" when the request named nobody. It is kept in the
// event the finished update writes, so the log says who moved the image.
func (r *Runner) StartHarnessUpdate(image, version, integrity, by string, rollback bool) error {
	if r.cfg.HarnessBuilder == nil || r.cfg.HarnessSwap == nil {
		return ErrNoHarnessBuilder
	}
	// An image the runner does not have is built only as another base of one
	// it has (ADR-0035), and there is nothing to roll one back to.
	adding := !r.hasImage(image)
	if adding && (rollback || !r.canAddImage(image)) {
		return fmt.Errorf("%w %q", ErrUnknownImage, image)
	}
	if !SemverRe.MatchString(version) {
		return fmt.Errorf("%w %q", ErrBadVersion, version)
	}
	if !IntegrityRe.MatchString(integrity) {
		return fmt.Errorf("%w %q", ErrBadIntegrity, integrity)
	}
	// The version the image carries now is what the event's "from" says;
	// it is read before the build, because the swap replaces it.
	from := r.imageVersion(image)
	if from == "" && !adding {
		// An image built before manifests existed carries no version: the
		// log says "unknown" rather than an arrow with nothing before it.
		from = "unknown"
	}
	// A rollback restores the previous image, so its event and state name
	// that version, not the version the request carried.
	to := version
	if rollback && r.cfg.HarnessPrev != nil {
		if v, ok := r.cfg.HarnessPrev(image); ok {
			to = v
		}
	}
	r.updateMu.Lock()
	if r.deleting[image] {
		r.updateMu.Unlock()
		return fmt.Errorf("%w for %q", ErrAlreadyDeleting, image)
	}
	if st, ok := r.updates[image]; ok && (st.State == HarnessUpdateBuilding || st.State == HarnessUpdateWaiting) {
		r.updateMu.Unlock()
		return fmt.Errorf("%w for %q", ErrAlreadyBuilding, image)
	}
	st := HarnessUpdate{State: HarnessUpdateBuilding, At: time.Now()}
	r.updates[image] = st
	r.activityUpdateState(image, to, st.State)
	r.updateMu.Unlock()
	r.notify(st)
	go func() {
		entries, staging, err := r.cfg.HarnessBuilder(image, version, integrity, rollback)
		r.updateMu.Lock()
		if err != nil {
			// A build failure that knows the raw output keeps it for the
			// runner's own log: the state and the event wear the mapped
			// sentence, never the script's tail. Both are the script's
			// text - the mapped one can quote a line of it - and the
			// script's text can carry what the request carried, so a
			// newline would end the entry early and forge the next one
			// and an escape would drive a terminal reading the log. Both
			// are neutralised here rather than left to the handler's
			// escaping, and the raw tail is already capped (tailOf, the
			// last 2 KiB).
			var be *UpdateBuildError
			if errors.As(err, &be) {
				r.cfg.Log.Info("harness update build failed", "image", safetext.LogField(image),
					"reason", safetext.Line(be.Mapped), "output", safetext.Line(be.Raw))
			}
			st := failedUpdate(r.updates[image], err.Error())
			r.updates[image] = st
			r.recordUpdateLocked(HarnessUpdateEvent{
				At: st.At, By: by, Image: image, From: from, To: to,
				State: HarnessUpdateFailed, Reason: err.Error(), Rollback: rollback,
			})
			r.updateMu.Unlock()
			r.notify(st)
			return
		}
		r.updateMu.Unlock()
		// The build ran alongside the jobs; the swap waits for them. The
		// hold goes on before the wait, so a job that starts in the gap
		// between the last check and the swap is held like the rest, and
		// it is renewed on every poll: a wait that outlasts the first
		// lease must not swap with the image un-held. A hold that cannot
		// go on fails the update rather than swapping anyway. The image is
		// the one this update already checked, so the only refusal left is
		// one the update itself must not survive.
		for !adding { // no job can wait for or run on an image nobody has
			if herr := r.HoldImage(image, DefaultImageHoldTTL); herr != nil {
				r.updateMu.Lock()
				st := failedUpdate(r.updates[image], herr.Error())
				r.updates[image] = st
				r.recordUpdateLocked(HarnessUpdateEvent{
					At: st.At, By: by, Image: image, From: from, To: to,
					State: HarnessUpdateFailed, Reason: herr.Error(), Rollback: rollback,
				})
				r.updateMu.Unlock()
				r.notify(st)
				return
			}
			n := r.jobsUsingImage(image)
			if n == 0 {
				break
			}
			st := HarnessUpdate{State: HarnessUpdateWaiting, Detail: updateWaitDetail(n, r.waitingSessions(image)), At: time.Now()}
			r.updateMu.Lock()
			r.updates[image] = st
			r.activityUpdateState(image, to, st.State)
			r.updateMu.Unlock()
			r.notify(st)
			time.Sleep(updatePoll)
		}
		serr := r.cfg.HarnessSwap(staging, image)
		if serr == nil && adding {
			serr = r.addImage(image)
		}
		r.updateMu.Lock()
		if serr != nil {
			st := failedUpdate(r.updates[image], serr.Error())
			r.updates[image] = st
			r.recordUpdateLocked(HarnessUpdateEvent{
				At: st.At, By: by, Image: image, From: from, To: to,
				State: HarnessUpdateFailed, Reason: serr.Error(), Rollback: rollback,
			})
			r.updateMu.Unlock()
			r.ReleaseImage(image)
			r.notify(st)
			return
		}
		st := HarnessUpdate{State: HarnessUpdateReady, Detail: to, At: time.Now()}
		r.updates[image] = st
		r.recordUpdateLocked(HarnessUpdateEvent{
			At: st.At, By: by, Image: image, From: from, To: to,
			State: HarnessUpdateReady, Rollback: rollback,
		})
		// The next job sees the manifest the new image carries; the jobs
		// already running keep the version they were submitted with.
		r.harnessMu.Lock()
		if r.cfg.Harnesses == nil {
			r.cfg.Harnesses = map[string][]HarnessVersion{}
		}
		r.cfg.Harnesses[image] = entries
		r.harnessMu.Unlock()
		// This update wrote its own event: the new file is not news.
		if r.cfg.HarnessRead != nil {
			if _, stamp, ok := r.cfg.HarnessRead(image); ok {
				r.harnessStamps[image] = stamp
			}
		}
		r.updateMu.Unlock()
		// Only now may the jobs held across the swap start: before, they
		// would be recorded with the version the swap replaced.
		r.ReleaseImage(image)
		r.notify(st)
	}()
	return nil
}

// jobsUsingImage counts the jobs that boot from an image and are not
// finished with it: provisioning, running or waiting for a message. A
// waiting session's VM is booted from the image, so the swap waits for it.
func (r *Runner) jobsUsingImage(image string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, j := range r.jobs {
		if jobBootsImage(j, image) {
			n++
		}
	}
	return n
}

// waitingSessions counts the sessions that wait for a message: they boot
// from the image like the running ones, and a person must end them before
// the swap, so the detail names them.
func (r *Runner) waitingSessions(image string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, j := range r.jobs {
		if j.State == StateWaiting && j.spec.Image == image {
			n++
		}
	}
	return n
}

// jobBootsImage reports whether a job's VM boots from the image and is not
// finished with it.
func jobBootsImage(j *job, image string) bool {
	return (j.State == StateProvisioning || j.State == StateRunning || j.State == StateWaiting) && j.spec.Image == image
}

// updateWaitDetail is what the swap says while it waits: how many jobs
// still boot from the image, and how many of them are sessions a person
// must end.
func updateWaitDetail(total, waiting int) string {
	d := fmt.Sprintf("waits for %d %s", total, pluralN(total, "job", "jobs"))
	if waiting > 0 {
		d += fmt.Sprintf(" (%d %s waiting for you)", waiting, pluralN(waiting, "session", "sessions"))
	}
	return d
}

func pluralN(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// holdLease is one image's hold: when it went on and when it ends. A hold
// is a lease and not a lock, so the runner never waits for its holder to
// come back and take it off.
type holdLease struct {
	since time.Time
	until time.Time
}

// HoldImage holds new jobs for an image: they queue while the lease runs,
// as they do across the few ms of a swap. An update driven from the Control
// Center over ssh holds the image before it waits for the jobs that already
// boot from it, so the wait ends none of them and the swap sees none
// starting; it renews the lease on every poll, and ReleaseImage takes the
// hold off again.
//
// ttl is how long the lease lasts: nothing (0 or less) means
// DefaultImageHoldTTL, and more than MaxImageHoldTTL is cut down to it. A
// hold that is already on keeps the time it went on and only moves its
// end, so "held since" survives the renewals.
func (r *Runner) HoldImage(image string, ttl time.Duration) error {
	if !r.hasImage(image) {
		return fmt.Errorf("%w %q", ErrUnknownImage, image)
	}
	if ttl <= 0 {
		ttl = DefaultImageHoldTTL
	}
	ttl = min(ttl, MaxImageHoldTTL)
	now := r.cfg.Now()
	r.swapMu.Lock()
	h := r.holds[image]
	if h.since.IsZero() {
		h.since = now
	}
	h.until = now.Add(ttl)
	r.holds[image] = h
	r.swapMu.Unlock()
	r.wakeScheduler() // the sweeper must not sleep past the new end
	return nil
}

// ReleaseImage lets the jobs held for an image start again.
func (r *Runner) ReleaseImage(image string) {
	// The hold of an update over ssh comes off right after its swap: the
	// version is read again before the held jobs start on it.
	r.refreshHarness(image)
	r.swapMu.Lock()
	delete(r.holds, image)
	r.swapMu.Unlock()
	r.dispatch()
}

// ImageHoldState reports whether an image is held, how long the lease
// lasts, and how many jobs still boot from it.
func (r *Runner) ImageHoldState(image string) ImageHold {
	h := r.lease(image)
	h.Jobs = r.jobsUsingImage(image)
	return h
}

// lease is one image's hold as the runner reports it: whether the lease is
// still running, and when it went on and ends. A lease that has run out
// reads as not held even before the sweeper comes for it, so nobody is
// told an image is held when it is not.
func (r *Runner) lease(image string) ImageHold {
	r.swapMu.Lock()
	defer r.swapMu.Unlock()
	h, ok := r.holds[image]
	if !ok || !r.cfg.Now().Before(h.until) {
		return ImageHold{}
	}
	return ImageHold{Held: true, Since: h.since, Until: h.until}
}

// imageHeld reports whether an image's lease is still running.
func (r *Runner) imageHeld(image string) bool {
	return r.lease(image).Held
}

// expireHolds releases the holds whose lease ran out and lets their jobs
// start: a Control Center that died mid-update must not queue an image's
// jobs for ever. It runs from the scheduler's own loop, which wakes at the
// nearest end.
func (r *Runner) expireHolds() {
	now := r.cfg.Now()
	r.swapMu.Lock()
	var expired []string
	for image, h := range r.holds {
		if !now.Before(h.until) {
			expired = append(expired, image)
			delete(r.holds, image)
		}
	}
	r.swapMu.Unlock()
	slices.Sort(expired)
	for _, image := range expired {
		r.cfg.Log.Info("image hold on " + safetext.LogField(image) + " expired; jobs start again")
	}
	if len(expired) > 0 {
		r.dispatch()
	}
}

// holdDeadline is the nearest lease end, zero when no image is held: what
// the scheduler waits for so an expired hold is released on time.
func (r *Runner) holdDeadline() time.Time {
	r.swapMu.Lock()
	defer r.swapMu.Unlock()
	var nearest time.Time
	for _, h := range r.holds {
		if nearest.IsZero() || h.until.Before(nearest) {
			nearest = h.until
		}
	}
	return nearest
}

// imageVersion is the version an image carries now, as its manifest
// reports it, or "" when it carries none: no version is ever guessed.
func (r *Runner) imageVersion(image string) string {
	r.harnessMu.RLock()
	defer r.harnessMu.RUnlock()
	if vs := r.cfg.Harnesses[image]; len(vs) > 0 {
		return vs[0].Version
	}
	return ""
}

// UpdateBySSH is who the update log names for an image that was replaced
// from outside the runner: install-runner.sh swaps it over ssh.
const UpdateBySSH = "ssh update"

// readHarnessStamps remembers which manifest files the versions read at
// start came from.
func (r *Runner) readHarnessStamps() {
	r.harnessStamps = map[string]string{}
	if r.cfg.HarnessRead == nil {
		return
	}
	for _, image := range r.imageNames() {
		if _, stamp, ok := r.cfg.HarnessRead(image); ok {
			r.harnessStamps[image] = stamp
		}
	}
}

// refreshHarness reads an image's version again when its manifest file is
// another one than the version was read from, and writes the change to the
// update log: an update over ssh replaces the image without a word to the
// runner, and a job must not be recorded with the version before it. The
// runner's own update is left alone while it runs: it records itself.
func (r *Runner) refreshHarness(image string) {
	if r.cfg.HarnessRead == nil || !r.hasImage(image) {
		return
	}
	r.updateMu.Lock()
	defer r.updateMu.Unlock()
	if st := r.updates[image].State; st == HarnessUpdateBuilding || st == HarnessUpdateWaiting {
		return
	}
	entries, stamp, ok := r.cfg.HarnessRead(image)
	if !ok || stamp == r.harnessStamps[image] {
		return
	}
	r.harnessStamps[image] = stamp
	version := func(vs []HarnessVersion) string {
		if len(vs) > 0 && vs[0].Version != "" {
			return vs[0].Version
		}
		return "unknown"
	}
	// The table is replaced, never written into: New got it from its caller.
	r.harnessMu.Lock()
	from := version(r.cfg.Harnesses[image])
	next := maps.Clone(r.cfg.Harnesses)
	if next == nil {
		next = map[string][]HarnessVersion{}
	}
	next[image] = entries
	r.cfg.Harnesses = next
	r.harnessMu.Unlock()
	to := version(entries)
	// An older result ("failed", or "ready" at another version) is about
	// the image that was replaced.
	delete(r.updates, image)
	r.recordUpdateLocked(HarnessUpdateEvent{
		At: r.cfg.Now(), By: UpdateBySSH, Image: image, From: from, To: to, State: HarnessUpdateReady,
	})
	r.cfg.Log.Info("an image was replaced from outside the runner",
		"image", safetext.LogField(image), "from", safetext.LogField(from), "to", safetext.LogField(to))
}

// recordUpdateLocked writes one finished update to the event log, oldest
// dropped first, and keeps it beside the runner's state: a restart must not
// lose who moved the image and what came of it. r.updateMu is held.
func (r *Runner) recordUpdateLocked(e HarnessUpdateEvent) {
	// The states the update log records (failed, ready, deleted) are the
	// other half of the update's activity; building and waiting are
	// recorded where the state itself is set.
	r.activityUpdateState(e.Image, e.To, e.State)
	r.updateEvents = append(r.updateEvents, e)
	if len(r.updateEvents) > maxUpdateEvents {
		r.updateEvents = append([]HarnessUpdateEvent(nil), r.updateEvents[len(r.updateEvents)-maxUpdateEvents:]...)
	}
	if r.cfg.UpdateEventsFile != "" {
		if err := saveUpdateEvents(r.cfg.UpdateEventsFile, r.updateEvents); err != nil {
			r.cfg.Log.Warn("the update log could not be written", "error", err)
		}
	}
}

// loadUpdateEvents reads the persisted event log: the last maxUpdateEvents
// lines of it, so a restart picks up where the log left off. A file that is
// not there, or a line that is not one, is not an error: the log is a
// memory of updates, not a promise.
func loadUpdateEvents(path string) []HarnessUpdateEvent {
	//nolint:gosec // the runner's own state directory names the file
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []HarnessUpdateEvent
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var e HarnessUpdateEvent
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	if len(out) > maxUpdateEvents {
		out = out[len(out)-maxUpdateEvents:]
	}
	return out
}

// saveUpdateEvents writes the whole log again: the file stays small (the
// cap is maxUpdateEvents lines) and an append that races a trim cannot
// leave a half line behind.
func saveUpdateEvents(path string, events []HarnessUpdateEvent) error {
	var b strings.Builder
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			continue
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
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

// harnessUpdateEvents returns a copy of the event log for the status.
func (r *Runner) harnessUpdateEvents() []HarnessUpdateEvent {
	r.updateMu.RLock()
	defer r.updateMu.RUnlock()
	return slices.Clone(r.updateEvents)
}

// KeptImages lists the images this runner keeps on disk for image: the live
// one and the previous one. A runner whose provider keeps no images on disk
// answers ErrNoHarnessBuilder, like the update door.
func (r *Runner) KeptImages(image string) ([]KeptImage, error) {
	if r.cfg.HarnessKept == nil {
		return nil, ErrNoHarnessBuilder
	}
	if !r.hasImage(image) {
		return nil, ErrUnknownImage
	}
	return r.cfg.HarnessKept(image)
}

// DeleteKeptImage removes one kept image and writes it to the update log:
// the log says which version went and how much space the delete freed. A
// build in flight for the image is refused - a build rotates the previous
// image, so deleting under one pulls the directory out from under the swap -
// and so is a delete that is already removing it. The delete reserves the
// image for as long as it runs, so an update asked for meanwhile is refused
// too: the two touch the same directory and must not overlap.
//
// An image a job still boots from, or whose lease is still running, is
// refused as well: the delete would pull the directory out from under the VM.
func (r *Runner) DeleteKeptImage(image, version, by string) (int64, error) {
	if r.cfg.HarnessDeleteKept == nil {
		return 0, ErrNoHarnessBuilder
	}
	if !r.hasImage(image) {
		return 0, ErrUnknownImage
	}
	if r.imageHeld(image) || r.jobsUsingImage(image) > 0 {
		return 0, ErrImageInUse
	}
	r.updateMu.Lock()
	if r.deleting[image] {
		r.updateMu.Unlock()
		return 0, ErrAlreadyDeleting
	}
	if st, ok := r.updates[image]; ok && (st.State == HarnessUpdateBuilding || st.State == HarnessUpdateWaiting) {
		r.updateMu.Unlock()
		return 0, ErrAlreadyBuilding
	}
	r.deleting[image] = true
	r.updateMu.Unlock()
	defer func() {
		r.updateMu.Lock()
		delete(r.deleting, image)
		r.updateMu.Unlock()
	}()
	freed, err := r.cfg.HarnessDeleteKept(image, version)
	if err != nil {
		return 0, err
	}
	r.updateMu.Lock()
	r.recordUpdateLocked(HarnessUpdateEvent{
		At:     time.Now(),
		By:     by,
		Image:  image,
		To:     version,
		State:  HarnessUpdateDeleted,
		Reason: "freed " + humanBytes(freed),
	})
	r.updateMu.Unlock()
	return freed, nil
}

// humanBytes is a size in the words a person reads: one decimal and a unit,
// thousands apart. It names what a delete freed, never a raw byte count.
func humanBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit && exp < 4; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

// imageHolds returns the images held right now, with their leases, for the
// status: a queued job for one of them can say why it waits.
func (r *Runner) imageHolds() map[string]ImageHold {
	r.swapMu.Lock()
	defer r.swapMu.Unlock()
	now := r.cfg.Now()
	var out map[string]ImageHold
	for image, h := range r.holds {
		if !now.Before(h.until) {
			continue
		}
		if out == nil {
			out = map[string]ImageHold{}
		}
		out[image] = ImageHold{Held: true, Since: h.since, Until: h.until}
	}
	return out
}
