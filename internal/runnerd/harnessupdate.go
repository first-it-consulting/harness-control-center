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
