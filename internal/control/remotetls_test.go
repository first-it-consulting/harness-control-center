package control

import (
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
	first, err := remoteTLS(dir, r)
	if err != nil {
		t.Fatal(err)
	}
	second, err := remoteTLS(dir, r)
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

func TestRemoteTLSUsesTheUsersCertificate(t *testing.T) {
	dir := t.TempDir()
	cert, key := selfSignedPair(t)
	r := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.home.arpa"}, CertFile: cert, KeyFile: key}
	got, err := remoteTLS(dir, r)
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
	if _, err := remoteTLS(dir, r); err == nil {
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
