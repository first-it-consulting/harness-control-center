package control

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Without a certificate of the user's own, the Control Center makes one:
// a small CA plus a server certificate, kept in the config dir and
// reused on every restart so the phone trusts the CA once.

func TestRemoteTLSCreatesAndReuses(t *testing.T) {
	dir := t.TempDir()
	r := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa", "192.168.1.10"}}
	first, err := remoteTLS(dir, r, mustNames(t, r))
	if err != nil {
		t.Fatal(err)
	}
	second, err := remoteTLS(dir, r, mustNames(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint != second.Fingerprint {
		t.Errorf("a restart made a new CA: %s vs %s", first.Fingerprint, second.Fingerprint)
	}
	if _, err := os.Stat(filepath.Join(dir, "remote-ca.key")); err != nil {
		t.Error("the CA key is not in the config dir:", err)
	}
	// Windows has no Unix modes: the key is protected there by the user
	// profile's ACL, and Go reports 0666 after a successful chmod.
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(dir, "remote-ca.key")); err == nil && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("the CA key is readable by others: %v", info.Mode())
		}
	}
	// The server certificate chains to the CA and names the listener.
	leaf := first.Cert.Leaf
	// The auto names are in too: the listen address itself and this
	// machine's own names, without anyone typing them. (The certificate
	// is built through effectiveHosts, which uses the plain rule; the
	// extra Bonjour name from scutil is the listener's, not required
	// here.)
	// (The caller passes the machine's names; the certificate names
	// exactly the set it was given.)
	for _, n := range mustNames(t, r) {
		if n == "hcc.home.arpa" {
			continue // checked below by name
		}
		found := n == "192.168.1.10"
		for _, d := range leaf.DNSNames {
			if d == n {
				found = true
			}
		}
		if !found {
			t.Errorf("the certificate does not name %s: %v", n, leaf.DNSNames)
		}
	}
	if leaf.SignatureAlgorithm != x509.ECDSAWithSHA256 {
		t.Errorf("server cert signature %v, want ECDSA-SHA256", leaf.SignatureAlgorithm)
	}
	if _, ok := leaf.PublicKey.(*ecdsa.PublicKey); !ok || leaf.PublicKey.(*ecdsa.PublicKey).Curve != elliptic.P256() {
		t.Error("the server certificate is not ECDSA P-256")
	}
	// The certificate is backdated an hour for clock skew; from now it
	// may still not live longer than the browsers' 397 days.
	if left := time.Until(leaf.NotAfter); left > 397*24*time.Hour {
		t.Errorf("the server certificate is valid for %v from now, at most 397 days", left)
	}
	want := map[string]bool{"hcc.home.arpa": false, "192.168.1.10": false}
	for _, n := range leaf.DNSNames {
		want[n] = true
	}
	for _, ip := range leaf.IPAddresses {
		want[ip.String()] = true
	}
	for n, seen := range want {
		if !seen {
			t.Errorf("the certificate does not cover %s", n)
		}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(first.CAPEM) {
		t.Fatal("the CA is not valid PEM")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Error("the server certificate does not chain to the CA:", err)
	}
	// The fingerprint is the CA's SHA-256, hex with colons.
	caBlock, _ := pem.Decode(first.CAPEM)
	ca, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !ca.IsCA || !ca.BasicConstraintsValid {
		t.Error("the downloaded certificate is not a CA certificate")
	}
	h := sha256.Sum256(ca.Raw)
	sum := hex.EncodeToString(h[:])
	if got := strings.ToLower(strings.ReplaceAll(first.Fingerprint, ":", "")); got != sum {
		t.Errorf("fingerprint %s, want the CA digest %s", first.Fingerprint, sum)
	}
}

// A new extra name reissues the server certificate with the new SANs -
// while the CA the phone trusted stays the same.
func TestRemoteTLSReissuesForANewName(t *testing.T) {
	dir := t.TempDir()
	r1 := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa"}}
	first, err := remoteTLS(dir, r1, mustNames(t, r1))
	if err != nil {
		t.Fatal(err)
	}
	r2 := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa", "hcc.fritz.box"}}
	second, err := remoteTLS(dir, r2, mustNames(t, r2))
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint != second.Fingerprint {
		t.Error("a new name replaced the CA; a paired phone would have to trust again")
	}
	found := false
	for _, d := range second.Cert.Leaf.DNSNames {
		if d == "hcc.fritz.box" {
			found = true
		}
	}
	if !found {
		t.Errorf("the reissued certificate does not name the new one: %v", second.Cert.Leaf.DNSNames)
	}
	if bytes.Equal(first.Cert.Leaf.Raw, second.Cert.Leaf.Raw) {
		t.Error("the certificate was not reissued for the new name")
	}
}

func TestRemoteTLSUsesTheUsersCertificate(t *testing.T) {
	dir := t.TempDir()
	cert, key := selfSignedPair(t)
	r := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa"}, CertFile: cert, KeyFile: key}
	got, err := remoteTLS(dir, r, mustNames(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if got.CAPEM != nil {
		t.Error("with the user's own certificate no CA is made")
	}
	if _, err := os.Stat(filepath.Join(dir, "remote-ca.key")); err == nil {
		t.Error("with the user's own certificate no CA key appears in the config dir")
	}
	if got.Fingerprint != "" {
		t.Errorf("fingerprint %q, want none without our own CA", got.Fingerprint)
	}
}

func TestRemoteTLSBadMaterial(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.pem")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa"}, CertFile: bad, KeyFile: bad}
	if _, err := remoteTLS(dir, r, mustNames(t, r)); err == nil {
		t.Error("a garbage certificate was accepted")
	}
}

// selfSignedPair writes a throwaway certificate and key for the "the
// user brought their own" test.
func selfSignedPair(t *testing.T) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "mine"},
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{"mine.lan"},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath = filepath.Join(dir, "c.pem")
	keyPath = filepath.Join(dir, "c.key")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// The private material must end up owner-only even when the file was
// there already with wider rights — os.WriteFile's mode only applies to
// newly created files.
func TestWriteOwnerOnlyForcesMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.key")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil { //nolint:gosec // deliberately loose: this is what writeOwnerOnly must fix
		t.Fatal(err)
	}
	if err := writeOwnerOnly(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no owner-only modes to check; the chmod there is a
	// no-op that must not fail the write.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v after writeOwnerOnly, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new" {
		t.Errorf("content %q", data)
	}
}

// mustNames gives a test the names remoteApply would compute: the
// configured names and the listen address, without depending on this
// machine's own name.
func mustNames(t *testing.T, r Remote) []string {
	t.Helper()
	names, err := effectiveHostsWith(r, func() []string { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return names
}
