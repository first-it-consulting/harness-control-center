package runnerd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// maxUpdateBy is how long the name an update carries may be. It reaches
// the runner's event log and the runner page, so it is a name and not a
// paragraph.
const maxUpdateBy = 64

// harnessUpdateRequest is what the Control Center sends to start an
// update (or a rollback): the image, the version and its integrity, the
// action, and the name of whoever asked for it. There is no URL field: the
// runner builds the fetch URL itself from the version, and the version and
// integrity are validated as strictly as they can be before anything runs.
type harnessUpdateRequest struct {
	Image     string `json:"image"`
	Version   string `json:"version"`
	Integrity string `json:"integrity"`
	Action    string `json:"action"`
	// By names the session or operator that asked for the update. It is
	// optional and kept as it came: the event log says "" when the request
	// named nobody, and never guesses.
	By string `json:"by"`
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
	// The name is kept as it came, on one line and no longer than a name:
	// it is written to the event log, where a second line would forge one.
	in.By = safetext.Line(in.By)
	if len(in.By) > maxUpdateBy {
		return in, "", errors.New("harness-update: the name is at most 64 characters")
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
	err = s.r.StartHarnessUpdate(in.Image, in.Version, in.Integrity, in.By, action == "rollback")
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"state": runner.HarnessUpdateBuilding, "image": in.Image, "version": in.Version})
	case errors.Is(err, runner.ErrNoHarnessBuilder):
		writeError(w, http.StatusNotImplemented, err)
	case errors.Is(err, runner.ErrAlreadyBuilding), errors.Is(err, runner.ErrAlreadyDeleting):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusBadRequest, err)
	}
}

// The hold door (ADR-0032). An update driven over ssh builds the image on
// the host and swaps it with install-runner.sh, so the runner never learns
// of it; the Control Center holds the image here instead, waits for the jobs
// that boot from it, swaps, and releases it. The hold is the runner's own
// hold lease - the one dispatch already consults - so a held image's new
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

// holdTTL reads ?ttl=<seconds>: whole seconds and nothing else, and never
// more than the runner's maximum. Nothing there means the default, which
// the runner supplies; a value that is not a number is refused rather than
// read as one.
func holdTTL(w http.ResponseWriter, req *http.Request) (time.Duration, bool) {
	raw := req.URL.Query().Get("ttl")
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		writeError(w, http.StatusBadRequest, errors.New("hold: the ttl is a number of seconds"))
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// holdImage holds new jobs for an image: they queue until the lease ends,
// either with DELETE /v1/images/{image}/hold or on its own when it runs
// out. ?ttl=<seconds> says how long; nothing says the runner's default.
// An image the runner does not carry is refused, so a hold is never
// silently a no-op.
func (s *Server) holdImage(w http.ResponseWriter, req *http.Request) {
	image, ok := holdImageName(w, req)
	if !ok {
		return
	}
	ttl, ok2 := holdTTL(w, req)
	if !ok2 {
		return
	}
	err := s.r.HoldImage(image, ttl)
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
