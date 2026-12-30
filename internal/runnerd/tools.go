// The tool names a runner can offer (ADR-0026): what the harness form's
// picker suggests as its owner types. The list is assembled on the runner,
// because the runner is the only place that knows its image's catalog and
// can reach its mirror.

package runnerd

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// toolQueryRe is the shape a package name may have, so a prefix that could
// not begin any real name is refused rather than searched for. Sixty-four
// characters is longer than any Alpine package name.
var toolQueryRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

const (
	// defaultToolLimit and maxToolLimit bound one answer. The picker shows a
	// handful of names; nothing should be able to ask a runner for its whole
	// index in a single response.
	defaultToolLimit = 20
	maxToolLimit     = 50
	maxToolQueryLen  = 64
)

// ToolsAvailable is what GET /v1/tools/available answers.
type ToolsAvailable struct {
	// Names are bare package names: the image's own catalog first, then the
	// mirror's, up to the limit asked for.
	Names []string `json:"names"`
	// Mirror is runner.MirrorOK, runner.MirrorUnreachable or
	// runner.MirrorNone. A word rather than an error, because a runner whose
	// mirror is down can still offer its own catalog, and the picker ought to
	// be able to say which of the two it is showing.
	Mirror string `json:"mirror"`
}

// toolsAvailable lists the tools this runner can offer.
//
//	GET /v1/tools/available?image=&q=&limit=
func (s *Server) toolsAvailable(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("q")
	if len(prefix) > maxToolQueryLen || (prefix != "" && !toolQueryRe.MatchString(prefix)) {
		writeError(w, http.StatusBadRequest, errors.New(
			"q must be at most 64 characters and may hold only the characters a package name may"))
		return
	}
	limit := defaultToolLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, errors.New("limit must be a positive number"))
			return
		}
		limit = min(n, maxToolLimit)
	}
	names, mirror := s.r.AvailableTools(r.Context(), q.Get("image"), prefix, limit)
	writeJSON(w, http.StatusOK, ToolsAvailable{Names: names, Mirror: mirror})
}

// ToolsAvailable asks the runner what tools it can offer for image, whose
// names begin with query. An empty image means every image the runner has;
// an empty query asks for everything the limit allows.
func (c *Client) ToolsAvailable(ctx context.Context, image, query string, limit int) (ToolsAvailable, error) {
	q := url.Values{}
	if image != "" {
		q.Set("image", image)
	}
	if query != "" {
		q.Set("q", query)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out ToolsAvailable
	err := c.do(ctx, http.MethodGet, routeToolsAvailable, "/v1/tools/available?"+q.Encode(), nil, &out)
	if out.Mirror == "" {
		out.Mirror = runner.MirrorNone
	}
	return out, err
}
