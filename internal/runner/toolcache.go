// What the runner's tool cache holds (ADR-0026), for the runner page to
// show. Read-only: nothing here fetches, evicts or deletes, so asking is
// free and a page that refreshes every few seconds cannot put load on the
// mirror or on the runner's disk.

package runner

import (
	"regexp"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// mirrorReleaseRe finds the release in a mirror's URL: Alpine's mirrors
// carry it in the path ("https://…/alpine/v3.24"), and a URL that names no
// release leaves the release empty rather than guessing one.
var mirrorReleaseRe = regexp.MustCompile(`/v([0-9]+\.[0-9]+)(?:/|$)`)

// mirrorRelease reads the release out of a mirror's URL, or "" when the
// URL does not name one.
func mirrorRelease(url string) string {
	m := mirrorReleaseRe.FindStringSubmatch(url)
	if m == nil {
		return ""
	}
	return m[1]
}

// maxHeldListed bounds the name@version list one answer carries. A runner
// that holds thousands of packages still answers in a bounded response; the
// caller compares the count against the length of the list and says how
// many it is not showing.
const maxHeldListed = 200

// ToolCache describes the packages a runner has fetched from its mirror and
// keeps between jobs.
type ToolCache struct {
	// Packages and Bytes are what the cache holds now.
	Packages int   `json:"packages"`
	Bytes    int64 `json:"bytes"`
	// Cap is the byte cap the cache may grow to before a fetch is refused.
	Cap int64 `json:"cap"`
	// Held lists cached packages as "name@version", sorted, at most
	// maxHeldListed of them.
	Held []string `json:"held,omitempty"`
	// Mirror is the state of the repositories this runner fetches from:
	// MirrorOK, MirrorUnreachable, MirrorNone, MirrorUntried or
	// MirrorPartial (some repositories answered and some did not).
	Mirror string `json:"mirror"`
	// Release is the Alpine release the mirror serves ("3.24"), read from
	// the mirror's own URL; empty when no configured mirror names one.
	Release string `json:"release,omitempty"`
	// IndexAt is when the package list the runner is working from was read
	// from the mirror; zero when it holds none.
	IndexAt time.Time `json:"indexAt,omitempty"`
}

// toolCacheStatus reports the cache. The runner's lock is held by the
// caller; nothing here calls back into the runner.
func (r *Runner) toolCacheStatus() ToolCache {
	out := ToolCache{Cap: tools.DefaultTotalCache, Mirror: MirrorNone}
	if r.cfg.ToolCache != nil {
		packages, _, bytes := r.cfg.ToolCache.Stats()
		out.Packages, out.Bytes = packages, bytes
		held := r.cfg.ToolCache.Sorted()
		if len(held) > maxHeldListed {
			held = held[:maxHeldListed]
		}
		out.Held = held
	}
	// A mirror that is configured but has not been asked yet is not
	// unreachable, and finding out would mean fetching, which a status
	// report must never do. Every repository of every image counts on its
	// own: a runner fetching from main and community says so when only one
	// of them answered (ADR-0027).
	var states []string
	var answered time.Time
	var release string
	for _, img := range r.imageNames() {
		src := r.cfg.ToolSources[img]
		if src.Mirror == "" || len(src.Repos) == 0 {
			continue
		}
		if release == "" {
			release = mirrorRelease(src.Mirror)
		}
		for _, repo := range src.Repos {
			at, failed := r.indexes.held(repoIndexKey(img, repo))
			states = append(states, repoState(at, failed))
			if !failed && (answered.IsZero() || at.After(answered)) {
				answered = at
			}
		}
	}
	out.Release = release
	if len(states) == 0 {
		return out
	}
	out.Mirror = foldMirror(states)
	if !answered.IsZero() {
		out.IndexAt = answered
	}
	return out
}
