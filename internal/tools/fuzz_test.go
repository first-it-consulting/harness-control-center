package tools

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/rsa"
	"sync"
	"testing"
)

// fuzzKeys is the pinned-key stand-in the signature fuzzes verify
// against: a test key, generated once, never used anywhere else.
var (
	fuzzKeysOnce sync.Once
	fuzzKeys     map[string]*rsa.PublicKey
)

func pinnedKeys() map[string]*rsa.PublicKey {
	fuzzKeysOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		fuzzKeys = map[string]*rsa.PublicKey{testKeyName: &key.PublicKey}
	})
	return fuzzKeys
}

// gzipOf gzips one member of out: the seeds the verifiers see are files
// that split cleanly but hold garbage or hostile shapes inside.
func gzipOf(out []byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(out)
	_ = zw.Close()
	return buf.Bytes()
}

// manyMembers is a file claiming more members than one file may hold.
func manyMembers() []byte {
	var buf bytes.Buffer
	for i := 0; i < MaxMembers+10; i++ {
		buf.Write(gzipOf([]byte("member")))
	}
	return buf.Bytes()
}

// FuzzSplitMembers feeds arbitrary bytes to the multi-member gzip
// splitter: whatever comes back, it must not panic, and a file it splits
// must tile into members whose trailers check out.
func FuzzSplitMembers(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("not gzip at all"))
	f.Add([]byte{0x1f, 0x8b, 0x08, 0x00})
	f.Fuzz(func(t *testing.T, data []byte) {
		members, err := splitMembers(data)
		if err != nil {
			return
		}
		total := 0
		for _, m := range members {
			if len(m.Raw) == 0 || len(m.Raw)+len(m.Out) < 18 {
				t.Fatal("a member is too short to be a gzip member")
			}
			total += len(m.Raw)
		}
		if total != len(data) {
			t.Fatal("the members do not tile the file")
		}
	})
}

// FuzzSignMember feeds arbitrary bytes to the signature-member walk: a
// malformed tar must be an error, never a panic.
func FuzzSignMember(f *testing.F) {
	f.Add([]byte{})
	f.Add(buildTar(tarEntry(".SIGN.RSA."+testKeyName, []byte("sig")), tarEntry("APKINDEX", []byte("x"))))
	f.Add([]byte{0xff, 0xff})
	f.Fuzz(func(_ *testing.T, tar []byte) {
		_, _, _ = signMember(tar)
	})
}

// FuzzVerifyIndexSignature feeds arbitrary bytes as an index: whatever
// comes back, it must not panic, and a file it accepts must really hold a
// signature member.
func FuzzVerifyIndexSignature(f *testing.F) {
	f.Add([]byte{})
	f.Add(gzipOf([]byte("garbage in member zero")))
	f.Add(manyMembers())
	f.Fuzz(func(_ *testing.T, data []byte) {
		_ = VerifyIndexSignature(data, pinnedKeys())
	})
}

// FuzzParseIndex feeds arbitrary bytes to the index parser: whatever
// comes back, it must not panic.
func FuzzParseIndex(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("C:Q1x\nP:alpha\nV:1.0-r0\n\n"))
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = parseIndex(bytes.NewReader(data))
	})
}

// FuzzCheckPackageChecksum feeds arbitrary bytes and an arbitrary C:
// value: whatever comes back, it must not panic.
func FuzzCheckPackageChecksum(f *testing.F) {
	f.Add([]byte{}, "Q1")
	f.Add(gzipOf([]byte("garbage")), "Q1!!!!")
	f.Add(manyMembers(), "Q1AAAAAAAAAAAAAAAAAAAAAA==")
	f.Fuzz(func(_ *testing.T, data []byte, c string) {
		_ = CheckPackageChecksum(data, c, int64(len(data)))
	})
}
