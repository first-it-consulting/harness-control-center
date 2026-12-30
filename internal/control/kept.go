package control

import (
	"context"
	"errors"
	"net/http"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// The kept images of one runner's harness image, as the Versions page shows
// them: the list the older-versions rows expand, and the delete that frees
// an old image. Both go to the runner's own API, which keeps the truth: the
// Control Center holds no second list and deletes nothing itself. A runner
// that keeps no images over its API answers 501, and the page shows no
// expand for it.

// runnerKeptImages answers GET /api/runners/{runner}/images/{image}/kept.
func (s *Server) runnerKeptImages(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.config().Runner(r.PathValue("runner"))
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound("no runner called "+r.PathValue("runner")))
		return
	}
	image := r.PathValue("image")
	if !harnessImageRe.MatchString(image) {
		writeError(w, http.StatusBadRequest, errString(image+" is not an image name"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()
	c, err := s.client(ref.Name)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	kept, err := c.KeptImages(ctx, image)
	if err != nil {
		writeRunnerCallError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, kept)
}

// runnerDeleteKeptImage answers DELETE
// /api/runners/{runner}/images/{image}/kept/{version}: it frees one kept
// image on the runner and reports the space. The delete names the owner, as
// the update does: the runner's update log says who freed it.
func (s *Server) runnerDeleteKeptImage(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.config().Runner(r.PathValue("runner"))
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound("no runner called "+r.PathValue("runner")))
		return
	}
	image := r.PathValue("image")
	if !harnessImageRe.MatchString(image) {
		writeError(w, http.StatusBadRequest, errString(image+" is not an image name"))
		return
	}
	version := r.PathValue("version")
	if !runner.SemverRe.MatchString(version) {
		writeError(w, http.StatusBadRequest, errString(version+" is not a version"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()
	c, err := s.client(ref.Name)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	freed, err := c.DeleteKeptImage(ctx, image, version, "owner")
	if err != nil {
		writeRunnerCallError(w, err)
		return
	}
	s.log.Info("kept image deleted", "runner", ref.Name, "image", image, "version", version)
	writeJSON(w, http.StatusOK, map[string]any{"freed": freed, "version": version})
}

// runnerRemoveImage answers DELETE /api/runners/{runner}/images/{image}: a
// base that was added to the runner goes again (ADR-0035).
func (s *Server) runnerRemoveImage(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.config().Runner(r.PathValue("runner"))
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound("no runner called "+r.PathValue("runner")))
		return
	}
	image := r.PathValue("image")
	if !harnessImageRe.MatchString(image) {
		writeError(w, http.StatusBadRequest, errString(image+" is not an image name"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()
	c, err := s.client(ref.Name)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	freed, err := c.RemoveImage(ctx, image, "owner")
	if err != nil {
		writeRunnerCallError(w, err)
		return
	}
	s.log.Info("image removed", "runner", ref.Name, "image", image)
	writeJSON(w, http.StatusOK, map[string]any{"freed": freed})
}

// writeRunnerCallError wears the runner's refusal as it came: a 4xx the
// runner chose (501 with no kept door, 404 for an image it does not carry,
// 409 while a build runs, while a delete removes the image or while a job
// still uses it) is the page's to show; anything else is a runner the Control
// Center could not reach.
func writeRunnerCallError(w http.ResponseWriter, err error) {
	var api *runnerd.APIError
	if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 {
		writeError(w, api.Status, err)
		return
	}
	writeError(w, http.StatusBadGateway, err)
}
