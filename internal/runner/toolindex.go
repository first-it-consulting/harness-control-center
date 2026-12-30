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

// toolIndexEntry is what the last attempt for one image produced: a verified
// index, or the fact that the attempt failed.
//
// A failure is kept, not thrown away, so the runner can say its mirror is
// not answering without starting a fetch to find out. It is never treated as
// a hit: get fetches again whenever failed is set.
type toolIndexEntry struct {
	ix     *tools.Index
	at     time.Time
	failed bool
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
	if e, ok := c.entries[key]; ok && !e.failed && c.now().Sub(e.at) < c.ttl {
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
	// A failure is remembered as well as a success, and never as a hit: the
	// next caller tries the mirror again.
	c.entries[key] = toolIndexEntry{ix: ix, at: c.now(), failed: err != nil}
	c.mu.Unlock()
	res <- toolIndexResult{ix: ix, err: err}
	close(res)
	return ix, err
}

// held reports what the last attempt for key left behind: the index it holds
// and when it read it, or that the attempt failed and when. Nothing is
// fetched here, so a caller that only wants to report the state can ask
// without putting a download on the mirror.
func (c *toolIndexes) held(key string) (at time.Time, failed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return time.Time{}, false
	}
	return e.at, e.failed
}

// The states of the mirror a runner fetches from, said plainly for the
// harness form and the runner page: whether the names a runner can offer came
// from the mirror at all, or only from what the image already carries.
//
// MirrorUntried is the fourth state: a mirror is configured and this runner
// has not asked it anything yet. It exists because calling a mirror that was
// never contacted unreachable would be a lie, and a report must not fetch to
// find out - the runner page asks every few seconds, and a runner whose
// mirror is down would be asked again every few seconds.
//
// MirrorPartial is the fifth, and the one a mirror with several
// repositories needs (ADR-0027): some of them answered and some did not, so
// the names on offer are real but not the whole answer. Saying "ok" would
// hide a repository the picker is silently missing; saying "unreachable"
// would hide the ones that are working.
const (
	MirrorOK          = "ok"
	MirrorUnreachable = "unreachable"
	MirrorNone        = "none"
	MirrorUntried     = "untried"
	MirrorPartial     = "partial"
)

// repoState is the state one repository's index is in. `failed` is true
// when this runner could not fetch it - asked and refused, or never able to
// ask at all - which outranks the clock: a repository that was never asked
// is untried, and calling that unreachable would be a lie.
func repoState(at time.Time, failed bool) string {
	switch {
	case failed:
		return MirrorUnreachable
	case at.IsZero():
		return MirrorUntried
	default:
		return MirrorOK
	}
}

// foldMirror combines the states of the repositories a runner fetches from
// into the one word the harness form and the runner page show.
func foldMirror(states []string) string {
	ok, bad, untried := 0, 0, 0
	for _, s := range states {
		switch s {
		case MirrorOK:
			ok++
		case MirrorUnreachable:
			bad++
		default:
			untried++
		}
	}
	switch {
	case ok == 0 && bad == 0:
		return MirrorUntried
	case bad == 0:
		return MirrorOK
	case ok == 0:
		return MirrorUnreachable
	default:
		return MirrorPartial
	}
}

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
	images := r.imageNames()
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
	var states []string
	configured := 0
	for _, img := range images {
		if cat := r.catalogOf(img); cat != nil {
			for _, p := range cat.Packages() {
				n, _, _ := strings.Cut(p, "@")
				if strings.HasPrefix(n, prefix) {
					add(n)
				}
			}
		}
		src := r.cfg.ToolSources[img]
		if src.Mirror == "" || len(src.Repos) == 0 {
			continue
		}
		configured += len(src.Repos)
		ixs, err := r.repoIndexes(ctx, img)
		if err != nil {
			// Nothing could be asked of any of them: a mirror this
			// runner will not fetch from, or keys that will not load.
			for range src.Repos {
				states = append(states, MirrorUnreachable)
			}
			continue
		}
		// A repository that did not answer is not a failure of the whole
		// answer: the names the others carry are still on offer, and a
		// pick from the missing one is refused when the job starts, which
		// is the check that decides.
		for _, repo := range src.Repos {
			at, failed := r.indexes.held(repoIndexKey(img, repo))
			states = append(states, repoState(at, failed))
		}
		if ixs == nil {
			continue
		}
		for _, n := range ixs.Names(prefix, limit) {
			add(n)
		}
	}
	if configured == 0 {
		return names, MirrorNone
	}
	return names, foldMirror(states)
}

// repoIndexKey is the index cache's name for one image's one repository.
// The separator cannot appear in an image name, so two images cannot
// collide on one entry.
func repoIndexKey(image, repo string) string { return image + "\x00" + repo }

// repoIndexes returns the image's repositories' verified indexes, in the
// order they are tried, or nil when none of them answered.
//
// Each repository's index is fetched and signature-verified on its own,
// against the same keys pinned at install, and kept under its own cache
// entry: a repository that stops answering does not take the others'
// package lists with it, and one whose signature fails is refused without
// touching the rest. Which repositories those were, and what state each is
// in, is read back from the cache with held - that is the one record of an
// attempt, so a report and a fetch cannot disagree about it.
//
// An error means nothing could be asked at all: no mirror configured, a
// repository name this runner will not fetch from, or keys that will not
// load.
func (r *Runner) repoIndexes(ctx context.Context, image string) (*tools.Indexes, error) {
	src := r.cfg.ToolSources[image]
	if src.Mirror == "" || len(src.Repos) == 0 {
		return nil, fmt.Errorf("runner: image %q has no mirror configured", image)
	}
	var repos []tools.RepoIndex
	for _, repo := range src.Repos {
		mirror, err := src.RepoMirror(repo)
		if err != nil {
			return nil, err
		}
		key := repoIndexKey(image, repo)
		ix, err := r.indexes.get(ctx, key, func(ctx context.Context) (*tools.Index, error) {
			keys, err := tools.LoadKeys(src.Keys)
			if err != nil {
				return nil, err
			}
			return tools.FetchIndex(ctx, mirror, keys, repo, tools.FetchOpts{})
		})
		if err != nil {
			continue
		}
		repos = append(repos, tools.RepoIndex{Name: repo, Index: ix, Mirror: mirror})
	}
	if len(repos) == 0 {
		return nil, nil
	}
	ixs, err := tools.NewIndexes(repos...)
	if err != nil {
		return nil, err
	}
	return ixs, nil
}
