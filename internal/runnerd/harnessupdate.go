package runnerd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// harnessUpdateRequest is what the Control Center sends to start an
// update (or a rollback): the image, the version and its integrity, and
// the action. There is no URL field: the runner builds the fetch URL
// itself from the version, and the version and integrity are validated
// as strictly as they can be before anything runs.
type harnessUpdateRequest struct {
	Image     string `json:"image"`
	Version   string `json:"version"`
	Integrity string `json:"integrity"`
	Action    string `json:"action"`
}

// parseHarnessUpdate reads and validates the request: strict JSON with no
// unknown field and nothing after it, an action of update or rollback, a
// version that is a version and an integrity that is an integrity. The
// action comes back defaulted ("update" when the request leaves it out).
func parseHarnessUpdate(data []byte) (harnessUpdateRequest, string, error) {
	var in harnessUpdateRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, "", err
	}
	var extra json.Token
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return in, "", errors.New("harness-update: trailing data after the request")
	}
	action := in.Action
	if action == "" {
		action = "update"
	}
	if action != "update" && action != "rollback" {
		return in, "", errors.New("harness-update: the action is update or rollback")
	}
	if !runner.SemverRe.MatchString(in.Version) {
		return in, "", errors.New("harness-update: the version is not a version")
	}
	if !runner.IntegrityRe.MatchString(in.Integrity) {
		return in, "", errors.New("harness-update: the integrity is not an integrity")
	}
	return in, action, nil
}

// harnessUpdate starts an image update in the background: the answer is
// 202 and the status carries the state from there on.
func (s *Server) harnessUpdate(w http.ResponseWriter, req *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, spec.MaxDocumentBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	in, action, err := parseHarnessUpdate(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	err = s.r.StartHarnessUpdate(in.Image, in.Version, in.Integrity, action == "rollback")
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"state": runner.HarnessUpdateBuilding, "image": in.Image, "version": in.Version})
	case errors.Is(err, runner.ErrNoHarnessBuilder):
		writeError(w, http.StatusNotImplemented, err)
	case errors.Is(err, runner.ErrAlreadyBuilding):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusBadRequest, err)
	}
}

// The hold door (ADR-0032). An update driven over ssh builds the image on
// the host and swaps it with install-runner.sh, so the runner never learns
// of it; the Control Center holds the image here instead, waits for the jobs
// that boot from it, swaps, and releases it. The hold is the runner's own
// swapping hold - the one dispatch already consults - so a held image's new
// jobs queue for as long as the hold is on.

// holdImageName is the image a hold names, checked as strictly as the
// Control Center and install-runner.sh check it: it reaches a path here and
// a directory on the host.
func holdImageName(w http.ResponseWriter, req *http.Request) (string, bool) {
	image := req.PathValue("image")
	if !runner.ImageRe.MatchString(image) {
		writeError(w, http.StatusBadRequest, errors.New("hold: the image is not an image name"))
		return "", false
	}
	return image, true
}

// holdImage holds new jobs for an image: they queue until the hold comes
// off with DELETE /v1/images/{image}/hold. An image the runner does not
// carry is refused, so a hold is never silently a no-op.
func (s *Server) holdImage(w http.ResponseWriter, req *http.Request) {
	image, ok := holdImageName(w, req)
	if !ok {
		return
	}
	err := s.r.HoldImage(image)
	if err != nil {
		if errors.Is(err, runner.ErrUnknownImage) {
			writeError(w, http.StatusNotFound, err)
		} else {
			writeError(w, http.StatusBadRequest, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, s.r.ImageHoldState(image))
}

// imageHold answers whether an image is held and how many jobs still boot
// from it: what an update polls while it waits for them to finish.
func (s *Server) imageHold(w http.ResponseWriter, req *http.Request) {
	image, ok := holdImageName(w, req)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.r.ImageHoldState(image))
}

// releaseImage takes the hold off an image, and the jobs it held start.
func (s *Server) releaseImage(w http.ResponseWriter, req *http.Request) {
	image, ok := holdImageName(w, req)
	if !ok {
		return
	}
	s.r.ReleaseImage(image)
	writeJSON(w, http.StatusOK, s.r.ImageHoldState(image))
}
