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
	// now, built again: an image change needs the same version rebuilt).
	Action string `json:"action"`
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
	if req.Action != "update" && req.Action != "rollback" && req.Action != "rebuild" {
		writeError(w, http.StatusBadRequest, errString("the action is update, rollback or rebuild"))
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
	target, installed := st.Target, harnessVersionOf(st, name)
	route := harnessUpdateRoute(target)
	// The build fetches the platform package, not the main one: the
	// integrity sent must be the tarball's, or the fetch refuses it.
	pk, ok := platformPackage(pkg, st.Arch)
	if !ok {
		writeError(w, http.StatusBadGateway, fmt.Errorf("%s reports the architecture %q, which has no platform package", ref.Name, st.Arch))
		return
	}

	var version, integrity string
	switch {
	case req.Action == "rollback" && route == "ssh":
		// The script swaps the image the runner carried before back into
		// place; it needs neither a version nor an integrity.
	case req.Action == "rollback" || req.Action == "rebuild":
		if installed == "" {
			word := "roll back to"
			if req.Action == "rebuild" {
				word = "rebuild"
			}
			writeError(w, http.StatusConflict, fmt.Errorf("%s reports no version for %s: it cannot say what to %s", ref.Name, name, word))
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
	if wireAction == "rebuild" {
		wireAction = "update"
	}
	if err := c.HarnessUpdate(ctx, name, version, integrity, wireAction, "owner"); err != nil {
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
	s.log.Info("harness update started", "runner", ref.Name, "image", name, "version", version, "rollback", req.Action == "rollback")
	writeJSON(w, http.StatusAccepted, map[string]string{"state": runner.HarnessUpdateBuilding, "image": name, "version": version})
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
