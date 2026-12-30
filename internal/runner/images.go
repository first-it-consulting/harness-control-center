package runner

import (
	"errors"
	"maps"
	"slices"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// The images a runner has are its configuration - and grow by one when a base
// is added while it runs (ADR-0035). imagesMu guards the list and the tool
// catalogs that go with it; everybody reads them through here.

// hasImage says whether the runner can boot an image.
func (r *Runner) hasImage(image string) bool {
	r.imagesMu.RLock()
	defer r.imagesMu.RUnlock()
	return slices.Contains(r.cfg.Images, image)
}

// imageNames is a copy of the images the runner has.
func (r *Runner) imageNames() []string {
	r.imagesMu.RLock()
	defer r.imagesMu.RUnlock()
	return slices.Clone(r.cfg.Images)
}

// catalogOf is an image's tool catalog, nil when it has none.
func (r *Runner) catalogOf(image string) *tools.Catalog {
	r.imagesMu.RLock()
	defer r.imagesMu.RUnlock()
	return r.cfg.Tools[image]
}

// canAddImage says whether an update may build an image the runner does not
// have yet: another base of an agent program it runs already. Anything else
// with an unknown name stays unknown - a request never invents an image.
func (r *Runner) canAddImage(image string) bool {
	program, base := spec.SplitImage(image)
	if _, under := spec.SplitImage(program); under != spec.BaseAlpine {
		return false // a base on a base
	}
	return r.cfg.HarnessAdd != nil && base != spec.BaseAlpine && program != spec.DefaultImage && r.hasImage(program)
}

// addableImages are the images canAddImage says yes to now: what the page may
// offer, by the program they carry. A runner from before says nothing, and is
// offered nothing.
func (r *Runner) addableImages() []string {
	var out []string
	for _, image := range r.imageNames() {
		for _, base := range spec.Bases {
			name := spec.ImageFor(image, base)
			if !r.hasImage(name) && r.canAddImage(name) {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// addImage takes a built image into service. The maps are replaced, never
// written into: New got them from its caller.
func (r *Runner) addImage(image string) error {
	cat, err := r.cfg.HarnessAdd(image)
	if err != nil {
		return err
	}
	r.imagesMu.Lock()
	defer r.imagesMu.Unlock()
	if !slices.Contains(r.cfg.Images, image) {
		r.cfg.Images = append(slices.Clone(r.cfg.Images), image)
	}
	next := map[string]*tools.Catalog{}
	for k, v := range r.cfg.Tools {
		next[k] = v
	}
	if cat != nil {
		next[image] = cat
	}
	r.cfg.Tools = next
	return nil
}

// ErrImageStays refuses to remove an image every agent without a base boots.
var ErrImageStays = errors.New("runner: only a base that was added can be removed")

// removableImages are the images RemoveImage takes: the bases that were added.
func (r *Runner) removableImages() []string {
	if r.cfg.HarnessRemove == nil {
		return nil
	}
	var out []string
	for _, image := range r.imageNames() {
		if _, base := spec.SplitImage(image); base != spec.BaseAlpine {
			out = append(out, image)
		}
	}
	slices.Sort(out)
	return out
}

// RemoveImage takes a base out of service and deletes its image, the version
// kept beside it too (ADR-0035). It waits for nobody: with a job that boots
// from it, one in the queue or a build under way it refuses. by names whoever
// asked, for the update log.
func (r *Runner) RemoveImage(image, by string) (int64, error) {
	if r.cfg.HarnessRemove == nil {
		return 0, ErrNoHarnessBuilder
	}
	if !r.hasImage(image) {
		return 0, ErrUnknownImage
	}
	if !slices.Contains(r.removableImages(), image) {
		return 0, ErrImageStays
	}
	if r.imageHeld(image) || r.jobsWaitingOrUsing(image) > 0 {
		return 0, ErrImageInUse
	}
	r.updateMu.Lock()
	if r.deleting[image] {
		r.updateMu.Unlock()
		return 0, ErrAlreadyDeleting
	}
	if st := r.updates[image].State; st == HarnessUpdateBuilding || st == HarnessUpdateWaiting {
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
	version := r.imageVersion(image)
	// Out of the list first: from here on a job that names it is refused with
	// the runner's own sentence instead of finding half an image.
	r.imagesMu.Lock()
	images, catalogs := r.cfg.Images, r.cfg.Tools
	r.cfg.Images = slices.DeleteFunc(slices.Clone(images), func(s string) bool { return s == image })
	r.cfg.Tools = maps.Clone(catalogs)
	delete(r.cfg.Tools, image)
	r.imagesMu.Unlock()
	putBack := func() {
		r.imagesMu.Lock()
		r.cfg.Images, r.cfg.Tools = images, catalogs
		r.imagesMu.Unlock()
	}
	// A job may have come in between the first look and the list.
	if r.jobsWaitingOrUsing(image) > 0 {
		putBack()
		return 0, ErrImageInUse
	}
	freed, err := r.cfg.HarnessRemove(image)
	if err != nil {
		putBack()
		return 0, err
	}
	r.harnessMu.Lock()
	r.cfg.Harnesses = maps.Clone(r.cfg.Harnesses)
	delete(r.cfg.Harnesses, image)
	r.harnessMu.Unlock()
	r.updateMu.Lock()
	delete(r.updates, image)
	delete(r.harnessStamps, image)
	r.recordUpdateLocked(HarnessUpdateEvent{
		At: r.cfg.Now(), By: by, Image: image, To: version, State: HarnessUpdateDeleted, Reason: "freed " + humanBytes(freed),
	})
	r.updateMu.Unlock()
	return freed, nil
}

// jobsWaitingOrUsing counts the jobs of an image that are not over, queued
// ones included: each would need the image to go on.
func (r *Runner) jobsWaitingOrUsing(image string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, j := range r.jobs {
		if j.spec.Image == image && !j.State.Terminal() {
			n++
		}
	}
	return n
}
