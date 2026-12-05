// The runner's tool cache (ADR-0026): fetched package files live here,
// content-addressed by the checksum the signed index carries, written
// atomically so a half-written entry never reads back, and locked per
// package so two fetches of one package cannot race. A corrupt or partial
// entry is detected on read and reported missing, so the caller refetches.
// The install-time tools.ext4 seeds the cache, so the image's defaults
// cost nothing at job time.

package tools

import (
	"crypto/sha1" // #nosec G505 -- the index's C: checksum is SHA-1 by Alpine's design (ADR-0026)
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Cache is a directory of package files, keyed by checksum.
type Cache struct {
	dir   string
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// manifestLine is one cache entry: checksum, name, version, size.
type manifestLine struct {
	checksum string
	name     string
	version  string
	size     int64
}

// Open opens (or makes) a cache directory.
func Open(dir string) (*Cache, error) {
	if err := os.MkdirAll(filepath.Join(dir, "by-checksum"), 0o750); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "locks"), 0o750); err != nil {
		return nil, err
	}
	return &Cache{dir: dir, locks: map[string]*sync.Mutex{}}, nil
}

// Dir is the cache directory.
func (c *Cache) Dir() string { return c.dir }

func (c *Cache) lock(checksum string) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.locks[checksum]
	if !ok {
		l = &sync.Mutex{}
		c.locks[checksum] = l
	}
	return l
}

func (c *Cache) manifestPath() string { return filepath.Join(c.dir, "manifest.txt") }

// hexRe is the cache directory's name for a checksum: the hex of the
// SHA-1 a C: value carries.
var hexRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// filePath is where a manifest line's file lives, or an error: a name,
// version or checksum that is not a plain path piece would steer the write
// out of the cache, so it is refused at the sink as well as at the parse.
func (c *Cache) filePath(m manifestLine) (string, error) {
	if !hexRe.MatchString(m.checksum) || !nameRe.MatchString(m.name) || !versionRe.MatchString(m.version) {
		return "", errors.New("tools: cache entry has an unusable name")
	}
	dir := filepath.Join(c.dir, "by-checksum", m.checksum)
	path := filepath.Join(dir, m.name+"-"+m.version+".apk")
	if filepath.Dir(path) != dir {
		return "", errors.New("tools: cache entry escapes its directory")
	}
	return path, nil
}

// manifest reads the cache's manifest; a manifest that cannot be read is
// an empty one, never a guess.
func (c *Cache) manifest() []manifestLine {
	data, err := os.ReadFile(c.manifestPath())
	if err != nil {
		return nil
	}
	var out []manifestLine
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		size, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			continue
		}
		line := manifestLine{checksum: f[0], name: f[1], version: f[2], size: size}
		if _, err := c.filePath(line); err != nil {
			continue
		}
		out = append(out, line)
	}
	return out
}

func (c *Cache) writeManifest(lines []manifestLine) error {
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&b, "%s %s %s %d\n", l.checksum, l.name, l.version, l.size)
	}
	tmp := c.manifestPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.manifestPath())
}

// Get returns a cached package file by its C: value. An entry whose file
// is missing or whose size does not match the manifest is reported
// missing, so the caller refetches it.
func (c *Cache) Get(cValue string) (data []byte, name string, ok bool) {
	hexKey, err := checksumHex(cValue)
	if err != nil {
		return nil, "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.manifest() {
		if l.checksum != hexKey {
			continue
		}
		path, err := c.filePath(l)
		if err != nil {
			return nil, "", false
		}
		data, err := os.ReadFile(path) // #nosec G304 -- filePath validated every piece of the path
		if err != nil || int64(len(data)) != l.size {
			return nil, "", false
		}
		return data, l.name + "-" + l.version + ".apk", true
	}
	return nil, "", false
}

// Add stores a verified package file: tmp plus rename, under the package's
// lock, and the manifest rewritten after it.
func (c *Cache) Add(p IndexPkg, data []byte) error {
	hexKey, err := checksumHex(p.Checksum)
	if err != nil {
		return err
	}
	lock := c.lock(hexKey)
	lock.Lock()
	defer lock.Unlock()
	line := manifestLine{checksum: hexKey, name: p.Name, version: p.Version}
	file, err := c.filePath(line)
	if err != nil {
		return err
	}
	dir := filepath.Join(c.dir, "by-checksum", hexKey)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := c.manifest()
	for i, l := range lines {
		if l.checksum == hexKey {
			lines[i] = manifestLine{checksum: hexKey, name: p.Name, version: p.Version, size: int64(len(data))}
			return c.writeManifest(lines)
		}
	}
	lines = append(lines, manifestLine{checksum: hexKey, name: p.Name, version: p.Version, size: int64(len(data))})
	return c.writeManifest(lines)
}

// Seed stores a package file that came from the install-time catalog: its
// C: value is computed from its own control member, the way the index
// carries it.
func (c *Cache) Seed(p IndexPkg, data []byte) error {
	cValue, err := packageChecksum(data)
	if err != nil {
		return err
	}
	p.Checksum = cValue
	return c.Add(p, data)
}

// packageChecksum is the C: value of a package file: "Q1" plus base64 of
// the SHA-1 of the raw bytes of its control member.
func packageChecksum(apk []byte) (string, error) {
	members, err := splitMembers(apk)
	if err != nil {
		return "", err
	}
	for _, m := range members {
		name, err := firstEntry(m.Out)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(name, ".SIGN.") {
			continue
		}
		sum := sha1.Sum(m.Raw) // #nosec G401 -- the index's C: checksum is SHA-1 by Alpine's design (ADR-0026)
		return "Q1" + base64.StdEncoding.EncodeToString(sum[:]), nil
	}
	return "", errors.New("tools: package holds no control member")
}

// GetByName returns a cached package file by its name, for the job that
// needs it staged. The path comes from the manifest, validated.
func (c *Cache) GetByName(name string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.manifest() {
		if l.name+"-"+l.version+".apk" == name {
			path, err := c.filePath(l)
			if err != nil {
				return nil, false
			}
			data, err := os.ReadFile(path) //nolint:gosec // filePath validated every piece of the path
			if err != nil {
				return nil, false
			}
			return data, true
		}
	}
	return nil, false
}

// Stats reports what the cache holds: packages, files and bytes.
// Stats reports what the cache holds: packages, files and bytes.
func (c *Cache) Stats() (packages, files, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := c.manifest()
	for _, l := range lines {
		packages++
		files++
		bytes += int(l.size)
	}
	return packages, files, bytes
}

// Sorted lists the cached packages as "name@version", for the UI.
func (c *Cache) Sorted() []string {
	c.mu.Lock()
	lines := c.manifest()
	c.mu.Unlock()
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.name+"@"+l.version)
	}
	sort.Strings(out)
	return out
}

// encodeHex is hex.EncodeToString, kept short for the call sites above.
func encodeHex(b []byte) string { return hex.EncodeToString(b) }
