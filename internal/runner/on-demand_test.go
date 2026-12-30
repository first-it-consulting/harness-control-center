// The on-demand half of the tools path (ADR-0026): what a harness asks for
// that the image's catalog does not carry is fetched from the mirror, bound
// to the signed index, cached, staged, and named in the task the guest
// reads. This is the reproduction: the whole path, from mirror to task,
// against fixtures with the real file shapes.

package runner

import (
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 -- apk's index signature and C: checksum are SHA-1 by Alpine's design (ADR-0026)
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// keyName is the pinned key's file name: the name a .SIGN member carries.
const keyName = "alpine-devel@lists.alpinelinux.org-6165ee59.rsa.pub"

// gzMember is one gzip member of a multi-member gzip file.
func gzMember(t *testing.T, out []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(out); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// tarEntry is one tar entry: the header and the payload, padded.
func tarEntry(name string, data []byte) []byte {
	var hdr [512]byte
	copy(hdr[0:100], name)
	copy(hdr[100:108], "0000644\x00")
	copy(hdr[108:116], "0000000\x00")
	copy(hdr[116:124], "0000000\x00")
	copy(hdr[124:136], []byte(fmt.Sprintf("%011o\x00", len(data))))
	copy(hdr[136:148], "00000000000\x00")
	hdr[156] = '0'
	copy(hdr[257:263], "ustar\x00")
	var out bytes.Buffer
	out.Write(hdr[:])
	out.Write(data)
	out.Write(bytes.Repeat([]byte{0}, (512-len(data)%512)%512))
	return out.Bytes()
}

// buildTar is a tar stream of entries, ended by the two zero blocks.
func buildTar(entries ...[]byte) []byte {
	var out bytes.Buffer
	for _, e := range entries {
		out.Write(e)
	}
	out.Write(bytes.Repeat([]byte{0}, 1024))
	return out.Bytes()
}

// apkFixture builds a package file the way a mirror carries one: a
// signature member, a control member and a data member, each its own gzip
// member. It returns the file and the C: value the index would carry for
// it - the SHA-1 of the control member's raw bytes.
func apkFixture(t *testing.T, name, version string) (data []byte, cValue string) {
	t.Helper()
	sign := gzMember(t, buildTar(tarEntry(".SIGN.RSA."+keyName, []byte("not checked here"))))
	control := gzMember(t, buildTar(tarEntry(".PKGINFO", []byte("pkgname = "+name+"\npkgver = "+version+"\n"))))
	body := gzMember(t, buildTar(tarEntry("usr/bin/"+name, []byte("#!/bin/sh\n"))))
	sum := sha1.Sum(control) // #nosec G401 -- the index's C: checksum is SHA-1 by Alpine's design (ADR-0026)
	cValue = "Q1" + base64.StdEncoding.EncodeToString(sum[:])
	return append(append(append([]byte{}, sign...), control...), body...), cValue
}

// TestOnDemandToolReachesTheTask is the reproduction: a harness granting a
// tool the image's catalog does not carry must produce a task whose
// .tools.files names the fetched package and a spec carrying the packages
// to stage - the whole on-demand path, from mirror to task.
//
// The mirror is https-only (NewMirror refuses http), so the test server is
// a TLS server and the runner must be given a way to trust its
// certificate; today there is no such way, which is itself part of what
// this test pins.
func TestOnDemandToolReachesTheTask(t *testing.T) {
	apk, cValue := apkFixture(t, "testtool", "1.0-r0")
	files := map[string][]byte{"testtool-1.0-r0.apk": apk}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var index strings.Builder
	fmt.Fprintf(&index, "C:%s\nP:testtool\nV:1.0-r0\n\n", cValue)
	rest := gzMember(t, buildTar(tarEntry("APKINDEX", []byte(index.String()))))
	sum := sha1.Sum(rest) // #nosec G401 -- apk signs its index with SHA-1 (ADR-0026)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	tarball := append(gzMember(t, buildTar(tarEntry(".SIGN.RSA."+keyName, sig))), rest...)

	// The mirror lays a repository out under <root>/<repo>/<arch>/.
	prefix := "/main/" + tools.DefaultArch + "/"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == prefix+"APKINDEX.tar.gz" {
			_, _ = w.Write(tarball)
			return
		}
		if body, ok := files[strings.TrimPrefix(r.URL.Path, prefix)]; ok {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	keys := t.TempDir()
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, keyName), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := newFakeProvider()
	r, err := New(Config{
		Provider:    p,
		Target:      "local",
		Images:      []string{"base", "claude-code"},
		ToolSources: map[string]tools.Source{"claude-code": {Mirror: srv.URL, Repos: []string{"main"}, Keys: keys, Client: srv.Client()}},
		ToolCache:   cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })

	h, err := spec.Parse([]byte(`
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: hello}
spec:
  runtime: claude-code
  target: local
  prompt: hi
  sandbox: {image: claude-code, cpus: 2, memoryMiB: 512, timeout: 10m}
  permissions: {tools: {install: [testtool]}}
`))
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.Submit(h)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitState(t, r, id, StateSucceeded)
	if len(p.startedSpecs()) != 1 {
		t.Fatalf("started %d jobs, want 1", len(p.startedSpecs()))
	}
	s := p.startedSpecs()[0]
	if !s.Tools {
		t.Error("no tool drive is attached")
	}
	if len(s.ToolPackages) != 1 || s.ToolPackages[0].Name != "testtool-1.0-r0.apk" {
		t.Errorf("spec.ToolPackages = %+v, want the fetched apk", s.ToolPackages)
	}
	var task Task
	if err := json.Unmarshal(s.Task, &task); err != nil {
		t.Fatal(err)
	}
	if task.Tools == nil || !slices.Equal(task.Tools.Packages, []string{"testtool"}) || !slices.Equal(task.Tools.Files, []string{"testtool-1.0-r0.apk"}) {
		t.Errorf("task tools = %+v, want packages [testtool] and files [testtool-1.0-r0.apk]", task.Tools)
	}
}
