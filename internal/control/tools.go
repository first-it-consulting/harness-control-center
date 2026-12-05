// The tool names a runner can offer (ADR-0026), for the harness form's
// picker. The Control Center holds no list of its own and keeps no copy:
// the runner is the only place that knows its image's catalog and whether
// its mirror is answering, so every search is relayed and answered there.

package control

import (
	"context"
	"net/http"
)

// toolSuggestLimit is what one search asks a runner for. The picker shows a
// handful of names, so it never needs more, and fixing it here means the
// browser cannot ask a runner for its whole index however it is called.
const toolSuggestLimit = 20

// toolsAvailable relays the picker's search to the runner.
//
//	GET /api/runners/{runner}/tools/available?image=&q=
//
// An unknown runner is a 404; a runner that does not answer is a 502 with
// what it said, because the two need different words in the form: one is a
// name to fix, the other is a runner to start.
func (s *Server) toolsAvailable(w http.ResponseWriter, r *http.Request) {
	c, err := s.client(r.PathValue("runner"))
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()
	out, err := c.ToolsAvailable(ctx, q.Get("image"), q.Get("q"), toolSuggestLimit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
