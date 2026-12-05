// The trust chain of the packages a runner fetches on demand (ADR-0026):
// the mirror's index is verified against the keys pinned at install time,
// and every package is bound to that signed index by the checksum the
// index carries. apk in the guest verifies each package's own signature
// and data hash at install time; the runner does not re-implement it.
//
// Both the index and a package are multi-member gzip files: the signature
// member sits first in the first member, and the index's C: checksum is
// the SHA-1 of the raw bytes of the package's control member. Member ends
// are found by binary search over the deflate stream, because a gzip
// reader may read ahead past the member it was asked for.

package tools

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"crypto"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 -- apk's index signature and C: checksum are SHA-1 by Alpine's design (ADR-0026); the guest's apk re-verifies the package itself
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Caps on what one file may hold: a member's decompressed output and the
// whole file the runner reads off the mirror.
const (
	MaxMemberBytes = 64 << 20
	MaxFileBytes   = 256 << 20
	// MaxMembers bounds how many gzip members one file may hold: the
	// index and a package hold a handful, so a file claiming hundreds
	// is not one of ours and must not cost memory to read.
	MaxMembers = 64
)

var (
	// ErrNoKey is returned when no pinned key carries the signature's key name.
	ErrNoKey = errors.New("tools: no pinned key matches the signature's key name")
	// ErrTampered is returned when a signature or checksum does not hold.
	ErrTampered = errors.New("tools: signature or checksum does not hold")
	// ErrKeyType is returned when the signature uses a key type we do not verify.
	ErrKeyType = errors.New("tools: unsupported signature key type")
)

// Member is one gzip member of a multi-member gzip file: its raw bytes as
// they travelled and its decompressed output.
type Member struct {
	Raw []byte
	Out []byte
}

// splitMembers splits a multi-member gzip file into its members. A gzip
// reader stops after the first member and may read ahead past it, so each
// member's end is found by its own trailer: the eight bytes carrying the
// output's CRC32 and length, confirmed by inflating what precedes them.
func splitMembers(data []byte) ([]Member, error) {
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("tools: file exceeds %d bytes", MaxFileBytes)
	}
	var out []Member
	off := 0
	for off < len(data) {
		if len(out) >= MaxMembers {
			return nil, fmt.Errorf("tools: file holds more than %d gzip members", MaxMembers)
		}
		hdr, err := gzipHeaderLen(data[off:])
		if err != nil {
			return nil, fmt.Errorf("tools: gzip member at %d: %w", off, err)
		}
		gz, err := gzip.NewReader(bytes.NewReader(data[off:]))
		if err != nil {
			return nil, err
		}
		gz.Multistream(false)
		body, err := io.ReadAll(io.LimitReader(gz, MaxMemberBytes+1))
		if err != nil {
			return nil, err
		}
		if len(body) > MaxMemberBytes {
			return nil, errors.New("tools: gzip member exceeds the byte cap")
		}
		end, err := memberEnd(data, off+hdr, body)
		if err != nil {
			return nil, err
		}
		out = append(out, Member{Raw: data[off:end], Out: body})
		off = end
	}
	if len(out) == 0 {
		return nil, errors.New("tools: empty gzip file")
	}
	return out, nil
}

// gzipHeaderLen returns the length of the gzip header at the start of b.
func gzipHeaderLen(b []byte) (int, error) {
	if len(b) < 10 || b[0] != 0x1f || b[1] != 0x8b || b[2] != 8 {
		return 0, errors.New("not gzip")
	}
	n := 10
	flags := b[3]
	if flags&4 != 0 { // FEXTRA
		if len(b) < n+2 {
			return 0, errors.New("truncated gzip header")
		}
		n += 2 + int(binary.LittleEndian.Uint16(b[n:]))
	}
	if flags&8 != 0 { // FNAME
		for n < len(b) && b[n] != 0 {
			n++
		}
		n++
	}
	if flags&16 != 0 { // FCOMMENT
		for n < len(b) && b[n] != 0 {
			n++
		}
		n++
	}
	if flags&2 != 0 { // FHCRC
		n += 2
	}
	if n > len(b) {
		return 0, errors.New("truncated gzip header")
	}
	return n, nil
}

// memberEnd finds the exclusive end of the gzip member whose deflate
// stream starts at start and whose output is body: the first trailer -
// the member's own CRC32 and length - that the next bytes confirm (the
// next member's gzip magic, or the end of the file), and that inflates
// back to body. A wrong guess fails closed: the signature or checksum
// over the raw bytes then does not hold.
func memberEnd(data []byte, start int, body []byte) (int, error) {
	crc := crc32.ChecksumIEEE(body)
	for p := start; p+8 <= len(data); p++ {
		if binary.LittleEndian.Uint32(data[p:]) != crc {
			continue
		}
		if uint64(binary.LittleEndian.Uint32(data[p+4:])) != uint64(len(body)) {
			continue
		}
		if p+8 < len(data) && data[p+8] != 0x1f {
			continue
		}
		fr := flate.NewReader(bytes.NewReader(data[start:p]))
		got, err := io.ReadAll(io.LimitReader(fr, MaxMemberBytes+1))
		if err == nil && bytes.Equal(got, body) {
			return p + 8, nil
		}
	}
	return 0, errors.New("tools: gzip member has no valid end")
}

// signMember finds the first .SIGN.* member of a tar stream and returns
// its name and payload.
func signMember(tar []byte) (name string, payload []byte, err error) {
	// The signature member must hold the signature and nothing else: an
	// entry beside it is not covered by the signature (it signs the
	// members after this one), so it is refused rather than skipped. Only
	// PAX header records (typeflag x or g) may precede it; Alpine's own
	// tooling writes one.
	off := 0
	for off+512 <= len(tar) && tar[off] != 0 {
		hdr := tar[off : off+512]
		size := parseOctal(hdr[124:136])
		next := off + 512 + ((size+511)/512)*512
		if hdr[156] == 'x' || hdr[156] == 'g' {
			off = next
			continue
		}
		name = strings.TrimRight(string(hdr[0:100]), "\x00")
		if !strings.HasPrefix(name, ".SIGN.") {
			return "", nil, errors.New("tools: the signature member holds something other than the signature")
		}
		if off+512+size > len(tar) {
			return "", nil, errors.New("tools: signature member runs past the tar")
		}
		if next < len(tar) && tar[next] != 0 {
			return "", nil, errors.New("tools: the signature member holds more than the signature")
		}
		return name, tar[off+512 : off+512+size], nil
	}
	return "", nil, errors.New("tools: no signature member in the tar")
}

func parseOctal(b []byte) int {
	n := 0
	for _, c := range strings.TrimRight(string(b), "\x00 ") {
		if c < '0' || c > '7' {
			continue
		}
		n = n*8 + int(c-'0')
	}
	return n
}

// signatureKey maps a .SIGN member's name to the algorithm and the key
// name it carries: ".SIGN.RSA<...>.<key name>", where a bare RSA is
// SHA-1, as apk-tools' own table says.
func signatureKey(name string) (hash.Hash, crypto.Hash, string, error) {
	rest := strings.TrimPrefix(name, ".SIGN.")
	alg, key, ok := strings.Cut(rest, ".")
	if !ok {
		return nil, 0, "", ErrKeyType
	}
	switch alg {
	case "RSA":
		return sha1.New(), crypto.SHA1, key, nil // #nosec G401 -- apk's index signature algorithm, SHA-1 by Alpine's design (ADR-0026)
	case "RSA256":
		return sha256.New(), crypto.SHA256, key, nil
	case "RSA512":
		return sha512.New(), crypto.SHA512, key, nil
	default:
		return nil, 0, "", ErrKeyType
	}
}

// VerifyIndexSignature verifies the mirror index's own signature against
// the pinned keys: the signature member sits first in the first gzip
// member and covers the raw bytes of the gzip members that follow it.
func VerifyIndexSignature(data []byte, keys map[string]*rsa.PublicKey) error {
	members, err := splitMembers(data)
	if err != nil {
		return err
	}
	name, payload, err := signMember(members[0].Out)
	if err != nil {
		return err
	}
	h, algID, keyName, err := signatureKey(name)
	if err != nil {
		return err
	}
	key, ok := keys[keyName]
	if !ok {
		return ErrNoKey
	}
	var rest []byte
	for _, m := range members[1:] {
		rest = append(rest, m.Raw...)
	}
	h.Write(rest)
	if rsa.VerifyPKCS1v15(key, algID, h.Sum(nil), payload) != nil {
		return ErrTampered
	}
	return nil
}

// CheckPackageChecksum binds a fetched package to the signed index: the
// index's C: value is "Q1" plus base64 of the SHA-1 of the raw bytes of
// the package's control gzip member - the first member whose tar does not
// open with a signature member. A mismatch is refused, never cached.
func CheckPackageChecksum(apk []byte, cValue string, size int64) error {
	if !strings.HasPrefix(cValue, "Q1") {
		return fmt.Errorf("tools: unknown checksum marker %q", cValue[:min(len(cValue), 4)])
	}
	want, err := base64.StdEncoding.DecodeString(cValue[2:])
	if err != nil || len(want) != sha1.Size {
		return errors.New("tools: malformed checksum")
	}
	// A real index always carries S:; a list without it carries no size
	// claim to check against, and the checksum is the binding either way.
	if size > 0 && int64(len(apk)) != size {
		return errors.New("tools: checksum does not match the signed index: size")
	}
	members, err := splitMembers(apk)
	if err != nil {
		return err
	}
	for _, m := range members {
		name, err := firstEntry(m.Out)
		if err != nil {
			return err
		}
		if strings.HasPrefix(name, ".SIGN.") {
			continue
		}
		h := sha1.Sum(m.Raw) // #nosec G401 -- the index's C: checksum is SHA-1 by Alpine's design (ADR-0026)
		if !bytes.Equal(h[:], want) {
			return errors.New("tools: checksum does not match the signed index")
		}
		return nil
	}
	return errors.New("tools: package holds no control member")
}

// firstEntry returns the name of the first real tar member of a stream:
// real Alpine packages lead their members with extended-header entries
// ("./PaxHeaders/..."), which say nothing about what the member holds.
func firstEntry(tar []byte) (string, error) {
	for off := 0; off+512 <= len(tar); {
		name := strings.TrimRight(string(tar[off:off+100]), "\x00")
		size := parseOctal(tar[off+124 : off+136])
		if !strings.HasPrefix(name, "./PaxHeaders/") && !strings.HasPrefix(name, "PaxHeaders/") {
			return name, nil
		}
		off += 512 + ((size+511)/512)*512
	}
	return "", errors.New("tools: empty tar member")
}

// LoadKeys reads the public keys pinned at install time from a directory:
// every PEM public key file, by its name.
func LoadKeys(dir string) (map[string]*rsa.PublicKey, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		pemBytes, err := os.ReadFile(filepath.Join(dir, e.Name())) // #nosec G304 -- the directory is the one pinned at install time; the names come from ReadDir
		if err != nil {
			return nil, err
		}
		block, _ := pem.Decode(pemBytes)
		if block == nil {
			continue
		}
		pub, err := parsePublicKey(block)
		if err != nil {
			return nil, fmt.Errorf("tools: key %s: %w", e.Name(), err)
		}
		keys[e.Name()] = pub
	}
	return keys, nil
}

// parsePublicKey parses a PEM public key block: RSA only. Anything else
// is ErrKeyType - we verify RSA signatures and nothing else, and say so.
func parsePublicKey(block *pem.Block) (*rsa.PublicKey, error) {
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, ErrKeyType
	}
	return rsaPub, nil
}
