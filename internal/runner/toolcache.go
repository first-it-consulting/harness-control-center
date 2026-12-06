// What the runner's tool cache holds (ADR-0026), for the runner page to
// show. Read-only: nothing here fetches, evicts or deletes, so asking is
// free and a page that refreshes every few seconds cannot put load on the
// mirror or on the runner's disk.

package runner

import (
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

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
	// Mirror is the state of the mirrors this runner fetches from:
	// MirrorOK, MirrorUnreachable, MirrorNone or MirrorUntried.
	Mirror string `json:"mirror"`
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
	// report must never do.
	configured, answered, tried := 0, time.Time{}, false
	for _, img := range r.cfg.Images {
		if r.cfg.ToolSources[img].Mirror == "" {
			continue
		}
		configured++
		at, failed := r.indexes.held(img)
		if at.IsZero() {
			continue
		}
		tried = true
		if failed {
			continue
		}
		if answered.IsZero() || at.After(answered) {
			answered = at
		}
	}
	switch {
	case configured == 0:
		out.Mirror = MirrorNone
	case !answered.IsZero():
		out.Mirror, out.IndexAt = MirrorOK, answered
	case tried:
		out.Mirror = MirrorUnreachable
	default:
		out.Mirror = MirrorUntried
	}
	return out
}
