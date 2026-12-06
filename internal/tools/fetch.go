// Fetching the packages a runner does not have yet (ADR-0026): the
// mirror's index is parsed into packages and their dependencies, the
// closure of a harness's picks is resolved against what the image already
// has, and each missing package file is downloaded from the one configured
// https mirror, bound to the signed index by its C: checksum, and handed
// to the cache. A mirror is never followed to another host and never
// speaks http.

package tools

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// FetchOpts bounds one fetch: bytes per file, bytes per job, bytes the
// whole cache may hold, and the time one fetch may take.
type FetchOpts struct {
	PerFile    int64
	PerJob     int64
	TotalCache int64
	Timeout    time.Duration
	// IndexBytes caps the index tarball one fetch may read.
	IndexBytes int64
}

// DefaultTotalCache is the byte cap the whole tool cache may hold when a
// caller leaves FetchOpts.TotalCache at zero. It is exported because the
// runner reports the cap next to the bytes it holds: a number with nothing
// to compare it to says nothing about whether the cache is near full.
const DefaultTotalCache = 4 << 30

// Defaults when a caller leaves a bound at zero.
const (
	defaultPerFile = 64 << 20
	defaultPerJob  = 512 << 20
	defaultTimeout = 2 * time.Minute
)

func (o FetchOpts) withDefaults() FetchOpts {
	if o.PerFile <= 0 {
		o.PerFile = defaultPerFile
	}
	if o.PerJob <= 0 {
		o.PerJob = defaultPerJob
	}
	if o.TotalCache <= 0 {
		o.TotalCache = DefaultTotalCache
	}
	if o.IndexBytes <= 0 {
		o.IndexBytes = 64 << 20
	}
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	return o
}

// Mirror is the one https address a runner fetches from. HTTP lets a test
// stand in with its own client; the runner leaves it nil.
type Mirror struct {
	Base string
	HTTP *http.Client
}

// NewMirror accepts an https base URL and nothing else: no http, no
// userinfo, no path games. A redirect away from this host is refused at
// fetch time, not here.
func NewMirror(base string) (Mirror, error) {
	return NewMirrorWith(base, nil)
}

// NewMirrorWith is NewMirror with an http client to fetch through: a nil
// client keeps the default, which verifies against the system roots. Only
// a test passes one, to reach a mirror whose certificate authority is its
// own; the https-only rule is unchanged either way.
func NewMirrorWith(base string, client *http.Client) (Mirror, error) {
	u, err := url.Parse(base)
	if err != nil {
		return Mirror{}, fmt.Errorf("tools: mirror %q: %w", base, err)
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil {
		return Mirror{}, fmt.Errorf("tools: mirror must be an https URL without userinfo: %q", base)
	}
	return Mirror{Base: strings.TrimSuffix(u.String(), "/"), HTTP: client}, nil
}

// client is the mirror's http client: it refuses to follow a redirect to
// another host, which is where a mirror would hand the fetch to someone
// else.
func (m Mirror) client() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	u, err := url.Parse(m.Base)
	if err != nil {
		return &http.Client{}
	}
	host, port := u.Hostname(), u.Port()
	return &http.Client{CheckRedirect: redirectGuard(host, port)}
}

// redirectGuard is the mirror's redirect rule: a redirect may only stay on
// this mirror - https, no userinfo reintroduced, and the same host and
// port, compared without case, which a host name does not mind and a guard
// must not.
func redirectGuard(host, port string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" || req.URL.User != nil {
			return fmt.Errorf("tools: the mirror redirected to %q, which this runner will not follow", req.URL.String())
		}
		if !strings.EqualFold(req.URL.Hostname(), host) || req.URL.Port() != port {
			return fmt.Errorf("tools: the mirror redirected to another host (%s)", req.URL.Host)
		}
		return nil
	}
}

func (m Mirror) get(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.Base+"/"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tools: %s answered %s", path, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("tools: %s exceeds the byte cap", path)
	}
	return body, nil
}

// IndexPkg is one package the mirror's index offers.
type IndexPkg struct {
	Name     string
	Version  string
	Checksum string // the index's C: value: "Q1" plus base64 of the SHA-1
	// Size is the index's S: line: the package file's size in bytes.
	Size int64
	Deps []string
}

// File is the package file's name on the mirror.
func (p IndexPkg) File() string { return p.Name + "-" + p.Version + ".apk" }

// Index is a mirror's package index, by name.
type Index struct{ pkgs map[string]IndexPkg }

// ParseIndex reads an APKINDEX file: records start at their C: line and
// run to the next blank line.
func parseIndex(r io.Reader) (*Index, error) {
	body, err := io.ReadAll(io.LimitReader(r, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > MaxFileBytes {
		return nil, errors.New("tools: index exceeds the byte cap")
	}
	ix := &Index{pkgs: map[string]IndexPkg{}}
	var cur IndexPkg
	started := false
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			if started {
				if err := ix.add(cur); err != nil {
					return nil, err
				}
				cur, started = IndexPkg{}, false
			}
			continue
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch field {
		case "C":
			if started {
				if err := ix.add(cur); err != nil {
					return nil, err
				}
			}
			cur, started = IndexPkg{Checksum: value}, true
		case "S":
			cur.Size, _ = strconv.ParseInt(value, 10, 64)
		case "P":
			cur.Name = value
		case "V":
			cur.Version = value
		case "D":
			cur.Deps = append(cur.Deps, strings.Fields(value)...)
		}
	}
	if started {
		if err := ix.add(cur); err != nil {
			return nil, err
		}
	}
	if len(ix.pkgs) == 0 {
		return nil, errors.New("tools: index holds no packages")
	}
	return ix, nil
}

func (ix *Index) add(p IndexPkg) error {
	if p.Name == "" || p.Version == "" || p.Checksum == "" {
		return nil
	}
	// A name or version that is not a plain file-name piece is not a
	// package this runner could ever fetch or cache: refuse the index.
	if !indexNameRe.MatchString(p.Name) || !versionRe.MatchString(p.Version) {
		return fmt.Errorf("tools: index carries an unusable package name or version %q@%q", p.Name, p.Version)
	}
	ix.pkgs[p.Name] = p
	return nil
}

// IndexFromTarball reads the APKINDEX file out of a mirror's index
// tarball (the multi-member gzip whose first member holds the signature).
func IndexFromTarball(data []byte, keys map[string]*rsa.PublicKey) (*Index, error) {
	// Nothing parses an index whose signature did not hold: the keys are
	// the ones pinned at install, and an unverified tarball is an error
	// here, not a parse.
	if err := VerifyIndexSignature(data, keys); err != nil {
		return nil, err
	}
	members, err := splitMembers(data)
	if err != nil {
		return nil, err
	}
	// Only the members after the first are covered by the signature; the
	// first holds the signature alone (signMember refuses anything else),
	// so the index is read from the signed members only.
	for _, m := range members[1:] {
		for off := 0; off+512 <= len(m.Out); {
			hdr := m.Out[off : off+512]
			if hdr[0] == 0 {
				break
			}
			name := strings.TrimRight(string(hdr[0:100]), "\x00")
			size := parseOctal(hdr[124:136])
			if name == "APKINDEX" {
				end := off + 512 + size
				if end > len(m.Out) {
					return nil, errors.New("tools: APKINDEX runs past the tar")
				}
				return parseIndex(bytes.NewReader(m.Out[off+512 : end]))
			}
			off += 512 + ((size+511)/512)*512
		}
	}
	return nil, errors.New("tools: no APKINDEX in the tarball")
}

// Lookup returns the package a grant names: an unpinned name takes the
// index's version, a pinned one must match exactly.
func (ix *Index) Lookup(name, version string) (IndexPkg, bool) {
	p, ok := ix.pkgs[name]
	if !ok {
		return IndexPkg{}, false
	}
	if version != "" && version != p.Version {
		return IndexPkg{}, false
	}
	return p, true
}

// Names returns the package names in the index that begin with prefix,
// sorted, and at most limit of them. It exists so a picker can suggest
// names; nothing here decides what may be installed, and an empty prefix
// with no limit is the whole index, which is why callers bound both.
func (ix *Index) Names(prefix string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	var out []string
	for n := range ix.pkgs {
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), limit)]
}

// depName strips a dependency's version constraint and drops the
// pseudo-dependencies (cmd:, so:, pc:) that are not packages.
func depName(dep string) string {
	if strings.Contains(dep, ":") {
		return ""
	}
	name := dep
	for i, r := range dep {
		if strings.ContainsRune("=<>~( ", r) {
			name = dep[:i]
			break
		}
	}
	return name
}

// Closure returns the packages a pick needs: the pick and its
// dependencies, exact versions from the index, minus what `have` already
// holds. A dependency the index does not carry is an error: the job would
// run without a tool nobody saw.
func (ix *Index) Closure(name, version string, have map[string]bool) ([]IndexPkg, error) {
	root, ok := ix.Lookup(name, version)
	if !ok {
		return nil, fmt.Errorf("tools: %s@%s is not offered by this mirror", name, version)
	}
	var out []IndexPkg
	seen := map[string]bool{name: true}
	queue := []IndexPkg{root}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if !have[p.Name] {
			out = append(out, p)
		}
		for _, dep := range p.Deps {
			dn := depName(dep)
			if dn == "" || seen[dn] {
				continue
			}
			seen[dn] = true
			dp, ok := ix.Lookup(dn, "")
			if !ok {
				return nil, fmt.Errorf("tools: dependency %s of %s is not offered by this mirror", dn, p.Name)
			}
			queue = append(queue, dp)
		}
	}
	return out, nil
}

// Source is where one image's on-demand packages come from: the https
// mirror and the directory holding the keys its index signatures are
// checked against.
//
// Client is the http client the mirror is fetched with, and is never set
// from a config file (the tags keep it out of both): a runner trusts only
// the system roots, and only a test hands in a client that trusts a
// certificate authority of its own.
type Source struct {
	Mirror string
	Keys   string
	// Client is set by tests only; nil means the default client, which
	// verifies against the system roots.
	Client *http.Client `yaml:"-" json:"-"`
}

// FetchIndex downloads the mirror's index tarball and returns the index
// it holds, verified against the pinned keys: nothing downstream parses
// an index whose signature did not hold.
func FetchIndex(ctx context.Context, m Mirror, keys map[string]*rsa.PublicKey, opts FetchOpts) (*Index, error) {
	opts = opts.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	tarball, err := m.get(ctx, "APKINDEX.tar.gz", opts.IndexBytes)
	if err != nil {
		return nil, err
	}
	return IndexFromTarball(tarball, keys)
}

// Fetch downloads what a pick needs that the cache does not hold yet,
// binding every file to the signed index by its C: checksum before it is
// cached, and returns the package files' names.
func Fetch(ctx context.Context, m Mirror, ix *Index, cache *Cache, name, version string, have map[string]bool, opts FetchOpts) ([]string, error) {
	opts = opts.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	pkgs, err := ix.Closure(name, version, have)
	if err != nil {
		return nil, err
	}
	var files []string
	var jobBytes int64
	for _, p := range pkgs {
		if data, fname, ok := cache.Get(p.Checksum); ok {
			// A cache entry is trusted only as far as the signed index
			// says it is: re-check the binding before using it, and
			// fall through to a fetch when it does not hold.
			if err := CheckPackageChecksum(data, p.Checksum, p.Size); err == nil {
				files = append(files, fname)
				jobBytes += int64(len(data))
				if jobBytes > opts.PerJob {
					return nil, fmt.Errorf("tools: %s needs more than the per-job byte cap", name)
				}
				continue
			}
		}
		data, err := m.get(ctx, p.File(), opts.PerFile)
		if err != nil {
			return nil, err
		}
		if err := CheckPackageChecksum(data, p.Checksum, p.Size); err != nil {
			return nil, fmt.Errorf("tools: %s: %w", p.File(), err)
		}
		_, _, cacheBytes := cache.Stats()
		if cacheBytes+int64(len(data)) > opts.TotalCache {
			return nil, errors.New("tools: the tool cache is full; free space before fetching more")
		}
		if err := cache.Add(p, data); err != nil {
			return nil, err
		}
		jobBytes += int64(len(data))
		if jobBytes > opts.PerJob {
			return nil, fmt.Errorf("tools: %s needs more than the per-job byte cap", name)
		}
		files = append(files, p.File())
	}
	return files, nil
}

// checksumHex is the cache's name for a C: value: the hex of the SHA-1 it
// carries.
func checksumHex(cValue string) (string, error) {
	if !strings.HasPrefix(cValue, "Q1") {
		return "", fmt.Errorf("tools: unknown checksum marker %q", cValue)
	}
	raw, err := base64.StdEncoding.DecodeString(cValue[2:])
	if err != nil || len(raw) != 20 {
		return "", errors.New("tools: malformed checksum")
	}
	return encodeHex(raw), nil
}
