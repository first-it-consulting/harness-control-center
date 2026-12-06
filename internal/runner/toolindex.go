// The mirror's index, kept close (ADR-0026). Resolving a tool the image's
// catalog does not carry means reading the mirror's APKINDEX, and so does
// every search the harness form makes. Fetching it per job - or per
// keystroke - would put a multi-megabyte download on both paths, so the
// runner keeps the verified index in memory for a while.

package runner

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// toolIndexTTL is how long a verified index is kept. Six hours bounds how
// stale a package list can be without anyone noticing; it is only ever a
// list of names, because every package is still checked against the index
// the runner fetched before it is installed.
const toolIndexTTL = 6 * time.Hour

// toolIndexResult is what one fetch produced. Everyone waiting on the same
// image is handed this one result, so a burst of jobs or searches costs a
// single download and a single answer - including a single failure.
type toolIndexResult struct {
	ix  *tools.Index
	err error
}

type toolIndexEntry struct {
	ix *tools.Index
	at time.Time
}

// toolIndexes holds mirror indexes in memory, by image.
//
// Nothing is written to disk. An index is trusted only because the mirror
// signed it, and a copy on disk would have to be carried through the key
// loading and signature check again on every read to mean the same thing;
// letting the entry expire instead is the smaller thing to get right.
type toolIndexes struct {
	ttl time.Duration
	now func() time.Time

	mu      sync.Mutex
	entries map[string]toolIndexEntry
	waiting map[string]chan toolIndexResult
}

func newToolIndexes(ttl time.Duration, now func() time.Time) *toolIndexes {
	if now == nil {
		now = time.Now
	}
	return &toolIndexes{ttl: ttl, now: now,
		entries: map[string]toolIndexEntry{}, waiting: map[string]chan toolIndexResult{}}
}

// get returns the index for key, fetching it at most once per TTL.
//
// A caller that arrives while a fetch is under way waits for that fetch
// rather than starting a second one. A fetch that fails is reported to
// everyone waiting and is not kept, so the next caller tries the mirror
// again instead of being told about someone else's bad minute for six
// hours.
func (c *toolIndexes) get(ctx context.Context, key string, fetch func(context.Context) (*tools.Index, error)) (*tools.Index, error) {
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && c.now().Sub(e.at) < c.ttl {
		ix := e.ix
		c.mu.Unlock()
		return ix, nil
	}
	if wait, ok := c.waiting[key]; ok {
		c.mu.Unlock()
		select {
		case res := <-wait:
			return res.ix, res.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	res := make(chan toolIndexResult, 1)
	c.waiting[key] = res
	c.mu.Unlock()

	ix, err := fetch(ctx)

	c.mu.Lock()
	delete(c.waiting, key)
	if err == nil {
		c.entries[key] = toolIndexEntry{ix: ix, at: c.now()}
	}
	c.mu.Unlock()
	res <- toolIndexResult{ix: ix, err: err}
	close(res)
	return ix, err
}

// The states of the mirror a runner fetches from, said plainly for the
// harness form: whether the names it can suggest came from the mirror at
// all, or only from what the image already carries.
const (
	MirrorOK          = "ok"
	MirrorUnreachable = "unreachable"
	MirrorNone        = "none"
)

// AvailableTools lists the tool names this runner can offer, for the harness
// form to suggest as its owner types. The image's own catalog comes first -
// those packages are baked into the image and are there whatever the network
// is doing - then what the mirror carries under prefix, up to limit names
// between them.
//
// A mirror that is down or not configured is not a failure. The runner can
// still offer its catalog, and a picker that can say "your runner's mirror
// is not answering, so only its own tools are listed" is more use than one
// that returned an error and nothing. The state comes back as a word for
// the caller to show.
//
// Names are bare package names, which is what a harness stores; the versions
// the catalog carries are dropped, because a pick is a name and the runner
// resolves the version at run time. An empty image means every image this
// runner has.
func (r *Runner) AvailableTools(ctx context.Context, image, prefix string, limit int) (names []string, mirror string) {
	images := r.cfg.Images
	if image != "" {
		images = []string{image}
	}
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] && len(names) < limit {
			seen[name] = true
			names = append(names, name)
		}
	}
	configured, answered := 0, 0
	for _, img := range images {
		if cat := r.cfg.Tools[img]; cat != nil {
			for _, p := range cat.Packages() {
				n, _, _ := strings.Cut(p, "@")
				if strings.HasPrefix(n, prefix) {
					add(n)
				}
			}
		}
		if r.cfg.ToolSources[img].Mirror == "" {
			continue
		}
		configured++
		ix, err := r.mirrorIndex(ctx, img)
		if err != nil {
			continue // said by the state below, not by an error
		}
		answered++
		for _, n := range ix.Names(prefix, limit) {
			add(n)
		}
	}
	switch {
	case configured == 0:
		mirror = MirrorNone
	case answered > 0:
		mirror = MirrorOK
	default:
		mirror = MirrorUnreachable
	}
	return names, mirror
}

// mirrorIndex returns the image's mirror index, from the cache while it is
// fresh. Whatever comes back has already been checked against the keys
// pinned at install (tools.FetchIndex verifies the signature), and only a
// verified index is ever stored.
func (r *Runner) mirrorIndex(ctx context.Context, image string) (*tools.Index, error) {
	src := r.cfg.ToolSources[image]
	if src.Mirror == "" {
		return nil, fmt.Errorf("runner: image %q has no mirror configured", image)
	}
	return r.indexes.get(ctx, image, func(ctx context.Context) (*tools.Index, error) {
		mirror, err := tools.NewMirrorWith(src.Mirror, src.Client)
		if err != nil {
			return nil, err
		}
		keys, err := tools.LoadKeys(src.Keys)
		if err != nil {
			return nil, err
		}
		return tools.FetchIndex(ctx, mirror, keys, tools.FetchOpts{})
	})
}
