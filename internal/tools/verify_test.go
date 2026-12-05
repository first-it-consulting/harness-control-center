package tools

import (
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 -- apk's C: checksum and index signature are SHA-1 by Alpine's design (ADR-0026)
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"strings"
	"testing"
)

// The fixtures are built the way reality is: a multi-member gzip file
// whose first member's tar opens with a signature member, signed over the
// raw bytes of the members that follow (the index), or bound by the SHA-1
// of the raw control member (the package).

const testKeyName = "alpine-devel@lists.alpinelinux.org-6165ee59.rsa.pub"

func gzipMember(t *testing.T, out []byte) []byte {
	return gzipMemberLevel(t, out, gzip.DefaultCompression)
}

// gzipMemberLevel writes one gzip member at a given level: the same output
// at another level is another valid member with different raw bytes, which
// is how the tamper cases stay valid members whose signature or checksum
// no longer holds.
func gzipMemberLevel(t *testing.T, out []byte, level int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, level)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(out); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tarEntry(name string, data []byte) []byte {
	var hdr [512]byte
	copy(hdr[0:100], name)
	copy(hdr[100:108], "0000644\x00")
	copy(hdr[108:116], "0000000\x00")
	copy(hdr[116:124], "0000000\x00")
	size := []byte(fmtOctal(len(data)))
	copy(hdr[124:136], size)
	copy(hdr[136:148], "00000000000\x00")
	hdr[156] = '0'
	copy(hdr[257:263], "ustar\x00")
	var out bytes.Buffer
	out.Write(hdr[:])
	out.Write(data)
	pad := (512 - len(data)%512) % 512
	out.Write(make([]byte, pad))
	return out.Bytes()
}

func buildTar(entries ...[]byte) []byte {
	var out bytes.Buffer
	for _, e := range entries {
		out.Write(e)
	}
	out.Write(make([]byte, 1024)) // the two zero blocks end a tar
	return out.Bytes()
}

func fmtOctal(n int) string {
	if n == 0 {
		return "00000000000\x00"
	}
	var b [12]byte
	i := 11
	b[i] = 0
	i--
	for n > 0 && i >= 0 {
		b[i] = byte('0' + n%8)
		n /= 8
		i--
	}
	return string(b[:])
}

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func signSHA1(t *testing.T, key *rsa.PrivateKey, msg []byte) []byte {
	t.Helper()
	sum := sha1.Sum(msg) // #nosec G401 -- signing a fixture the way apk signs
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func TestVerifyIndexSignature(t *testing.T) {
	key := testKey(t)
	indexBody := []byte("P:aaudit\nV:0.7.2-r3\nC:Q1x\n")
	m1 := gzipMember(t, indexBody)
	sig := signSHA1(t, key, m1)
	m0 := gzipMember(t, buildTar(tarEntry(".SIGN.RSA."+testKeyName, sig), tarEntry("APKINDEX", indexBody)))
	data := append(append([]byte{}, m0...), m1...)

	keys := map[string]*rsa.PublicKey{testKeyName: &key.PublicKey}
	if err := VerifyIndexSignature(data, keys); err != nil {
		t.Fatalf("a genuine index was refused: %v", err)
	}

	// A tampered member: the same output, another valid member, and the
	// signature over its raw bytes no longer holds.
	other := gzipMemberLevel(t, indexBody, 9)
	if bytes.Equal(other, m1) {
		t.Fatal("the two compression levels produced the same member")
	}
	tampered := append(append([]byte{}, m0...), other...)
	if err := VerifyIndexSignature(tampered, keys); !errors.Is(err, ErrTampered) {
		t.Errorf("a tampered index gave %v, want ErrTampered", err)
	}

	// A key we did not pin: refused, never guessed.
	if err := VerifyIndexSignature(data, map[string]*rsa.PublicKey{}); !errors.Is(err, ErrNoKey) {
		t.Errorf("an unpinned key gave %v, want ErrNoKey", err)
	}

	// A key type we do not verify: refused.
	bad := gzipMember(t, buildTar(tarEntry(".SIGN.ed448x."+testKeyName, sig), tarEntry("APKINDEX", indexBody)))
	badData := append(append([]byte{}, bad...), m1...)
	if err := VerifyIndexSignature(badData, keys); !errors.Is(err, ErrKeyType) {
		t.Errorf("an unsupported key type gave %v, want ErrKeyType", err)
	}
}

func TestCheckPackageChecksum(t *testing.T) {
	control := buildTar(tarEntry(".PKGINFO", []byte("pkgbase: aaudit\n")), tarEntry("etc/", nil))
	signMemberBytes := buildTar(tarEntry(".SIGN.RSA."+testKeyName, []byte("not checked here")))
	m0 := gzipMember(t, signMemberBytes)
	m1 := gzipMember(t, control)
	m2 := gzipMember(t, buildTar(tarEntry("usr/bin/aaudit", []byte("#!/bin/sh\n"))))
	apk := append(append(append([]byte{}, m0...), m1...), m2...)

	sum := sha1.Sum(m1) // #nosec G401 -- the index's C: checksum is SHA-1 by Alpine's design (ADR-0026)
	good := "Q1" + base64.StdEncoding.EncodeToString(sum[:])
	if err := CheckPackageChecksum(apk, good, int64(len(apk))); err != nil {
		t.Fatalf("a genuine package was refused: %v", err)
	}

	// A tampered control member: the same control output, another valid
	// member, and the checksum over its raw bytes no longer holds.
	otherControl := gzipMemberLevel(t, control, 9)
	if bytes.Equal(otherControl, m1) {
		t.Fatal("the two compression levels produced the same member")
	}
	tampered := append(append(append([]byte{}, m0...), otherControl...), m2...)
	if err := CheckPackageChecksum(tampered, good, int64(len(tampered))); !errors.Is(err, ErrTampered) {
		if err == nil || !strings.Contains(err.Error(), "checksum does not match the signed index") {
			t.Errorf("a tampered package gave %v, want the signed-index refusal", err)
		}
	}

	// An unknown marker or a malformed checksum: refused.
	if err := CheckPackageChecksum(apk, "Q2"+good[2:], int64(len(apk))); err == nil {
		t.Error("an unknown checksum marker was accepted")
	}
	if err := CheckPackageChecksum(apk, "Q1!!!!", int64(len(apk))); err == nil {
		t.Error("a malformed checksum was accepted")
	}
}

func TestSplitMembers(t *testing.T) {
	a := gzipMember(t, []byte("first member output"))
	b := gzipMember(t, []byte("second member output, longer than the first"))
	members, err := splitMembers(append(append([]byte{}, a...), b...))
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 {
		t.Fatalf("split into %d members, want 2", len(members))
	}
	if string(members[0].Out) != "first member output" || string(members[1].Out) != "second member output, longer than the first" {
		t.Errorf("member output wrong: %q / %q", members[0].Out, members[1].Out)
	}
	if len(members[0].Raw)+len(members[1].Raw) != len(a)+len(b) {
		t.Error("the members do not tile the file")
	}
	// The raw bytes really are the gzip members: their trailers check out.
	for i, m := range members {
		want := crc32.ChecksumIEEE(m.Out)
		if got := binary.LittleEndian.Uint32(m.Raw[len(m.Raw)-8:]); got != want {
			t.Errorf("member %d trailer CRC wrong", i)
		}
	}
	if _, err := splitMembers([]byte("not gzip at all")); err == nil {
		t.Error("a non-gzip file was accepted")
	}
	// A file claiming more members than one file may hold: refused, not
	// read into memory member by member.
	var many []byte
	for i := 0; i < MaxMembers+10; i++ {
		many = append(many, gzipMember(t, []byte("member"))...)
	}
	if _, err := splitMembers(many); err == nil {
		t.Error("a file with too many members was accepted")
	}
}
