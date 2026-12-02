package spec

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v4"
)

// MaxBundleAgents is how many agents may travel with one supervisor in a
// single submission. A person reads the list before it runs, so it has to be
// short enough to read; a supervisor that needs more is really several
// supervisors.
const MaxBundleAgents = 32

// ParseBundle decodes one multi-document file: the first document is a
// supervisor harness and the rest are the agents it is in charge of
// (ADR-0023). The runner keeps what comes back as that supervisor job's
// catalog, so what a person approved at submit time is what may be started
// later - not whatever the library holds under those names by then.
//
// Every document goes through the same strict Parse rules as a harness on its
// own, and each is then checked against the first: it has to name this
// supervisor, and no two documents may carry the same name. A bundle that
// fails any of that is refused whole, because a bundle half accepted is a
// catalog with a stranger in it.
func ParseBundle(data []byte) (*Harness, []*Harness, error) {
	// One size limit for the whole bundle: 32 documents of the largest
	// allowed single file would not be a file anyone could review.
	if len(data) > MaxDocumentBytes {
		return nil, nil, &FieldError{Path: "spec", Msg: "this bundle is too big to check. A supervisor and its agents together have to fit the same size as one harness file."}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var docs []*Harness
	for {
		var h Harness
		if err := dec.Decode(&h); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, nil, plainParseError(data, err)
		}
		h.ApplyDefaults()
		if err := h.Validate(); err != nil {
			return nil, nil, fmt.Errorf("spec: document %d (%s): %w", len(docs)+1, h.Metadata.Name, err)
		}
		docs = append(docs, &h)
	}
	if len(docs) == 0 {
		return nil, nil, &FieldError{Path: "spec", Msg: "the file holds no harness at all."}
	}

	sup := docs[0]
	if sup.Spec.Supervise == nil {
		return nil, nil, &FieldError{Path: fmt.Sprintf("spec.supervise (document 1, %s)", sup.Metadata.Name),
			Msg: "the first document is not a supervisor. Set spec.supervise on the harness that is to watch the others, and put it first."}
	}
	agents := docs[1:]
	if len(agents) > MaxBundleAgents {
		return nil, nil, &FieldError{Path: "spec.supervise",
			Msg: fmt.Sprintf("%d agents is more than one supervisor may watch. %d is the most, and each of them has to be a harness you would run on its own.",
				len(agents), MaxBundleAgents)}
	}

	seen := map[string]bool{sup.Metadata.Name: true}
	for i, a := range agents {
		if seen[a.Metadata.Name] {
			role := "another agent"
			if a.Metadata.Name == sup.Metadata.Name {
				role = "the supervisor itself"
			}
			return nil, nil, &FieldError{Path: fmt.Sprintf("metadata.name (document %d)", i+2),
				Msg: fmt.Sprintf("the name %q is given twice in this bundle: once as %s and again as another document. A harness says each thing once.",
					a.Metadata.Name, role)}
		}
		seen[a.Metadata.Name] = true
		if a.Spec.Supervisor == "" {
			return nil, nil, &FieldError{Path: fmt.Sprintf("spec.supervisor (document %d, %s)", i+2, a.Metadata.Name),
				Msg: fmt.Sprintf("this agent names no supervisor, so it does not belong in this bundle. Set spec.supervisor: %s on it.", sup.Metadata.Name)}
		}
		if a.Spec.Supervisor != sup.Metadata.Name {
			return nil, nil, &FieldError{Path: fmt.Sprintf("spec.supervisor (document %d, %s)", i+2, a.Metadata.Name),
				Msg: fmt.Sprintf("this agent is supervised by %q, not by %s, so it cannot travel with this supervisor.",
					a.Spec.Supervisor, sup.Metadata.Name)}
		}
		if a.Spec.Supervise != nil {
			return nil, nil, &FieldError{Path: fmt.Sprintf("spec.supervise (document %d, %s)", i+2, a.Metadata.Name),
				Msg: "only the first document may be a supervisor; the agents it watches are ordinary harnesses."}
		}
	}
	return sup, agents, nil
}
