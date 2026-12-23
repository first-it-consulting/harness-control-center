package runnerd

import (
	"errors"
	"net/http"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// The kept images of one harness (the versions table's older versions): the
// list is the runner's own disk - the live image and the previous one beside
// it - and a delete names a version and reports the space it freed. Both
// doors refuse what the runner does not keep: an image it does not carry, a
// version nothing kept carries, the live image, and anything while a build
// for that image is in flight.

// keptImages answers GET /v1/images/{image}/kept: the images the runner
// keeps on disk for image, the live one first.
func (s *Server) keptImages(w http.ResponseWriter, req *http.Request) {
	image := req.PathValue("image")
	if !runner.ImageRe.MatchString(image) {
		writeError(w, http.StatusBadRequest, errors.New("kept: the image is not an image name"))
		return
	}
	kept, err := s.r.KeptImages(image)
	if err != nil {
		writeKeptError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, kept)
}

// deleteKeptImage answers DELETE /v1/images/{image}/kept/{version}: it
// removes the kept image that version names. ?by= names whoever asked, as
// the update door's request does; it reaches the update log as a name and
// nothing else.
func (s *Server) deleteKeptImage(w http.ResponseWriter, req *http.Request) {
	image := req.PathValue("image")
	if !runner.ImageRe.MatchString(image) {
		writeError(w, http.StatusBadRequest, errors.New("kept: the image is not an image name"))
		return
	}
	version := req.PathValue("version")
	if !runner.SemverRe.MatchString(version) {
		writeError(w, http.StatusBadRequest, errors.New("kept: the version is not a version"))
		return
	}
	by := safetext.Line(req.URL.Query().Get("by"))
	if len(by) > maxUpdateBy {
		writeError(w, http.StatusBadRequest, errors.New("kept: the name is at most 64 characters"))
		return
	}
	freed, err := s.r.DeleteKeptImage(image, version, by)
	if err != nil {
		writeKeptError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"freed": freed, "version": version})
}

// removeImage answers DELETE /v1/images/{image}: a base that was added goes
// again, with everything the runner keeps of it (ADR-0035). ?by= as above.
func (s *Server) removeImage(w http.ResponseWriter, req *http.Request) {
	image := req.PathValue("image")
	if !runner.ImageRe.MatchString(image) {
		writeError(w, http.StatusBadRequest, errors.New("images: that is not an image name"))
		return
	}
	by := safetext.Line(req.URL.Query().Get("by"))
	if len(by) > maxUpdateBy {
		writeError(w, http.StatusBadRequest, errors.New("images: the name is at most 64 characters"))
		return
	}
	freed, err := s.r.RemoveImage(image, by)
	if err != nil {
		writeKeptError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"freed": freed})
}

// writeKeptError wears the runner's refusal as it came: 501 when the runner
// keeps no images over its API, 404 for an image it does not carry, 409
// while a build is in flight, while a delete is removing the image or while a
// job still uses it, and 400 for a name or a version it refuses.
func writeKeptError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, runner.ErrNoHarnessBuilder):
		writeError(w, http.StatusNotImplemented, err)
	case errors.Is(err, runner.ErrUnknownImage):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, runner.ErrAlreadyBuilding), errors.Is(err, runner.ErrAlreadyDeleting), errors.Is(err, runner.ErrImageInUse), errors.Is(err, runner.ErrImageStays):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusBadRequest, err)
	}
}
