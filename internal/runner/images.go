package runner

import (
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
