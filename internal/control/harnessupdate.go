package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A harness update (ADR-0032): a person asks the Control Center to rebuild
// the image a harness runs in, at the version the npm registry names, or to
// roll that runner back to the image it carried before. This is an operator
// action, not an agent capability: it comes from the web UI under the same
// session and same-origin rules as every other mutating call, and it starts
// the build the repository already ships - deploy/install-runner.sh over
// ssh on a Linux runner, the runner's own API on a Mac. There is no second
// builder, and no URL in the request: the receiver builds the fetch URL
// from the version and verifies the tarball against the integrity.

// harnessUpdateRequest is POST /api/harness-catalog/{name}/update's body.
type harnessUpdateRequest struct {
	// Runner is the runner to update, by its name in control.yaml.
	Runner string `json:"runner"`
	// Action is "update" (the newest release), "rollback" (the version the
	// image carried before) or "rebuild" (the version the image carries
	// now, built again: an image change needs the same version rebuilt), or
	// "add" (an image on a base the runner does not have yet, at the version
	// it runs on its default one).
	Action string `json:"action"`
	// Base is the base of the image (spec.Bases); empty is the default.
	Base string `json:"base,omitempty"`
}

// harnessImageRe is the image an update names, as strictly as
// install-runner.sh takes it: it reaches a path on the runner host.
var harnessImageRe = runner.ImageRe

// harnessUpdateRoute answers how an update reaches a runner's build: a
// runner whose target is server:<name> is a Linux/KVM host, whose images
// install-runner.sh builds over ssh; every other target (a Mac's vz runner)
// updates over its own API, unprivileged.
func harnessUpdateRoute(target string) string {
	if strings.HasPrefix(target, "server:") {
		return "ssh"
	}
	return "api"
}

// harnessCatalogUpdate answers POST /api/harness-catalog/{name}/update: it
// updates one harness's image on one runner, or rolls it back. The version
// and the integrity are the registry's, never the request's.
func (s *Server) harnessCatalogUpdate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !slices.Contains(knownHarnesses, name) {
		writeError(w, http.StatusNotFound, errNotFound("no harness called "+name))
		return
	}
	pkg, ok := npmPackages[name]
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound("no registry entry for "+name))
		return
	}
	// The image a harness runs in is named after it (spec.Sandbox.Image),
	// and an image name reaches a path on the runner host.
	if !harnessImageRe.MatchString(name) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not an image name", name))
		return
	}
	var req harnessUpdateRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !slices.Contains([]string{"update", "rollback", "rebuild", "add"}, req.Action) {
		writeError(w, http.StatusBadRequest, errString("the action is update, rollback, rebuild or add"))
		return
	}
	// From here on the base is the entry of our own list, not the request's
	// text: it becomes part of an image name, a path and a log line.
	base := ""
	if req.Base != "" {
		i := slices.Index(spec.Bases, req.Base)
		if i < 0 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("the base must be one of %s", strings.Join(spec.Bases, ", ")))
			return
		}
		base = spec.Bases[i]
	}
	image := spec.ImageFor(name, base)
	if req.Action == "add" && image == name {
		writeError(w, http.StatusBadRequest, errString("every runner has the default base; name another one to add"))
		return
	}
	ref, ok := s.config().Runner(req.Runner)
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound("no runner called "+req.Runner))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()

	// The runner is asked, ssh or not: its target says how the update
	// reaches it, its architecture says which platform package the build
	// fetches, and on a rollback its manifest says the version the image
	// carries.
	c, err := s.client(ref.Name)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	st, err := c.Info(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	target, installed := st.Target, harnessVersionOf(st, image)
	route := harnessUpdateRoute(target)
	if image != name && route == "ssh" {
		writeError(w, http.StatusConflict, fmt.Errorf("%s is a Linux runner, and those cannot build the %s base yet", ref.Name, base))
		return
	}
	if req.Action == "add" {
		if !slices.Contains(st.AddableImages, image) {
			writeError(w, http.StatusConflict, fmt.Errorf("%s cannot add %s: it has it already, or its hcc is too old", ref.Name, image))
			return
		}
		installed = harnessVersionOf(st, name)
	}
	// The build fetches the platform package, not the main one: the
	// integrity sent must be the tarball's, or the fetch refuses it.
	pk, ok := platformPackage(pkg, st.Arch, base)
	if !ok {
		writeError(w, http.StatusBadGateway, fmt.Errorf("%s reports the architecture %q, which has no platform package", ref.Name, st.Arch))
		return
	}

	var version, integrity string
	switch {
	case req.Action == "rollback" && route == "ssh":
		// The script swaps the image the runner carried before back into
		// place; it needs neither a version nor an integrity.
	case req.Action == "add" && installed != "":
		// The two bases start at the same version: a difference between them
		// is then the base's and nothing else's.
		version = installed
	case req.Action == "rollback" || req.Action == "rebuild":
		if installed == "" {
			word := "roll back to"
			if req.Action == "rebuild" {
				word = "rebuild"
			}
			writeError(w, http.StatusConflict, fmt.Errorf("%s reports no version for %s: it cannot say what to %s", ref.Name, image, word))
			return
		}
		// The runner's door takes a version and an integrity even for a
		// rollback, and the newest release's checksum would be the wrong
		// answer for the version the image carries. A rebuild names that
		// same version: the image is built again, not moved.
		version = installed
	default:
		rel, err := registryReleaseFor(pkg)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		version = rel.Version
	}
	if version != "" {
		i, err := registryIntegrityFor(pk, version)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		integrity = i
	}

	if route == "ssh" {
		s.harnessUpdateOverSSH(w, ref, name, version, integrity, req.Action == "rollback")
		return
	}
	// The Control Center's sessions carry an opaque id and no operator name,
	// so the update names the owner: the log says who moved the image, and
	// the UI reads the owner as "you". A call that went straight to the
	// runner names nobody and reads "runner API".
	// The runner's door knows two actions: a rebuild is an update of the
	// version it is handed, so it goes as one.
	wireAction := req.Action
	if wireAction == "rebuild" || wireAction == "add" {
		wireAction = "update"
	}
	if err := c.HarnessUpdate(ctx, image, version, integrity, wireAction, "owner"); err != nil {
		var api *runnerd.APIError
		// The runner's own refusal is worn as it came: 501 when it cannot
		// build an image, 409 when an update of that image is already
		// running. A runner that cannot be reached is a 502.
		if errors.As(err, &api) && (api.Status == http.StatusNotImplemented || (api.Status >= 400 && api.Status < 500)) {
			writeError(w, api.Status, err)
			return
		}
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.log.Info("harness update started", "runner", ref.Name, "image", image, "version", version, "rollback", req.Action == "rollback")
	writeJSON(w, http.StatusAccepted, map[string]string{"state": runner.HarnessUpdateBuilding, "image": image, "version": version})
}

// harnessUpdateOverSSH starts install-runner.sh in its update mode on the
// runner host, in the background: a build takes minutes, so the answer is
// 202 and the runner's install state carries the log, as an install's does.
// The build runs alongside the runner's jobs; the swap holds the image,
// waits for the jobs that boot from it and swaps, so a running job is never
// ended (ADR-0032).
func (s *Server) harnessUpdateOverSSH(w http.ResponseWriter, ref RunnerRef, image, version, integrity string, rollback bool) {
	if err := s.installs.startUpdate(ref, "server:"+ref.Name, image, version, integrity, rollback); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	st, _ := s.installs.status(ref.Name)
	s.log.Info("harness update started", "runner", ref.Name, "image", image, "rollback", rollback)
	writeJSON(w, http.StatusAccepted, st)
}

// buildStepPrefix is what the image build writes before each phase, and
// buildCachePrefix the phase that says how much was already downloaded.
const (
	buildStepPrefix  = "== "
	buildCachePrefix = "cache: "
)

// sshUpdate is an update over ssh in the words a runner uses for its own
// (runner.HarnessUpdate): the runner behind ssh does not know it is being
// updated, only this Control Center does. ok is false when there is nothing
// to add to what the runner says - no image update, or one that ended well,
// which the runner reports itself.
func sshUpdate(st runnerInstallState) (u runner.HarnessUpdate, ok bool) {
	if st.Image == "" || (!st.Running && st.Error == "") {
		return u, false
	}
	for i := len(st.Log) - 1; i >= 0 && (u.Phase == "" || u.Cached == ""); i-- {
		line := strings.TrimPrefix(st.Log[i], buildStepPrefix)
		if u.Phase == "" {
			u.Phase = line
		}
		if u.Cached == "" && strings.HasPrefix(line, buildCachePrefix) {
			u.Cached = line
		}
	}
	if st.Running {
		u.State, u.At = runner.HarnessUpdateBuilding, st.Started
		return u, true
	}
	// The error is the command's ("exit status 1"); what went wrong is the
	// last thing it printed.
	detail := st.Error
	if strings.Contains(detail, "exit status") && u.Phase != "" {
		detail = u.Phase + " (" + detail + ")"
	}
	u.State, u.Detail, u.Phase, u.At = runner.HarnessUpdateFailed, detail, "", st.Ended
	return u, true
}

// fillUpdate puts an update over ssh into the runner's view, so a page reads
// one place for every runner. A failure is a line of the update log too; a
// success the runner logs itself, when it sees the new image.
func (s *Server) fillUpdate(v *RunnerView) {
	st, ok := s.installs.status(v.Name)
	if !ok || v.Status == nil {
		return
	}
	u, ok := sshUpdate(st)
	if !ok {
		return
	}
	// The image was replaced after the failure: that failure is history.
	for _, e := range v.Status.HarnessUpdateEvents {
		if u.State == runner.HarnessUpdateFailed && e.Image == st.Image && e.State == runner.HarnessUpdateReady && e.At.After(u.At) {
			return
		}
	}
	if v.Status.HarnessUpdates == nil {
		v.Status.HarnessUpdates = map[string]runner.HarnessUpdate{}
	}
	v.Status.HarnessUpdates[st.Image] = u
	if u.State != runner.HarnessUpdateFailed {
		return
	}
	from := harnessVersionOf(*v.Status, st.Image)
	if from == "" {
		from = "unknown"
	}
	to := st.Version
	if st.Rollback {
		to = v.Status.HarnessPrev[st.Image]
	}
	if to == "" {
		to = "unknown"
	}
	v.Status.HarnessUpdateEvents = append(v.Status.HarnessUpdateEvents, runner.HarnessUpdateEvent{
		At: u.At, By: "owner", Image: st.Image, From: from, To: to,
		State: runner.HarnessUpdateFailed, Reason: u.Detail, Rollback: st.Rollback,
	})
}

// The runner's hold on an image, as an update over ssh needs it: all three
// go to the runner's own API, over ssh for a Linux runner. An update that
// cannot hold the image does not swap it.
//
// The hold is a lease, so holding is also how it is renewed: the wait loop
// calls holdImage again on every poll, and a Control Center that dies stops
// renewing and the runner lets the jobs in by itself.
func (s *Server) holdImage(ctx context.Context, name, image string) error {
	c, err := s.client(name)
	if err != nil {
		return err
	}
	return c.ImageHold(ctx, image, imageHoldTTL)
}

func (s *Server) imageHold(ctx context.Context, name, image string) (runner.ImageHold, error) {
	c, err := s.client(name)
	if err != nil {
		return runner.ImageHold{}, err
	}
	return c.ImageHoldState(ctx, image)
}

func (s *Server) releaseImage(ctx context.Context, name, image string) error {
	c, err := s.client(name)
	if err != nil {
		return err
	}
	return c.ReleaseImage(ctx, image)
}

// harnessVersionOf is the version an image carries on a runner, as its
// manifest reports it, or "" when the runner reports none: no version is
// ever guessed.
func harnessVersionOf(st runner.Status, harness string) string {
	if vs := st.Harnesses[harness]; len(vs) > 0 {
		return vs[0].Version
	}
	return ""
}
