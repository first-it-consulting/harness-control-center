package control

// The remote listener's TLS material: the user's own certificate when
// they bring one, otherwise a small CA and a server certificate made
// once and kept in the config dir, so a phone that trusted the CA once
// keeps trusting it across restarts.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type remoteMaterial struct {
	Cert        tls.Certificate
	CAPEM       []byte // nil when the user brought their own certificate
	Fingerprint string // SHA-256 of our CA, colon-separated hex; "" for theirs
}

const (
	caLifetime     = 5 * 365 * 24 * time.Hour
	certLifetime   = 397 * 24 * time.Hour // browsers refuse to trust longer
	certRenewAfter = 30 * 24 * time.Hour
)

// remoteTLS returns the material to serve r, creating the config dir's
// CA and certificate on first use. names is what the self-made
// certificate will name - the caller's effectiveHostsWith result, the
// same set the listener answers to; "" names for a certificate the
// user brought are their business.
func remoteTLS(dir string, r Remote, names []string) (*remoteMaterial, error) {
	if r.CertFile != "" {
		cert, err := tls.LoadX509KeyPair(r.CertFile, r.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("remote certificate: %w", err)
		}
		if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
			return nil, fmt.Errorf("remote certificate: %w", err)
		}
		return &remoteMaterial{Cert: cert}, nil
	}
	caKeyPath := filepath.Join(dir, "remote-ca.key")
	caPath := filepath.Join(dir, "remote-ca.pem")
	certPath := filepath.Join(dir, "remote-server.crt")
	keyPath := filepath.Join(dir, "remote-server.key")
	caPEM, err := os.ReadFile(caPath) //nolint:gosec // our own file in the user-owned config dir
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	caKey, err := os.ReadFile(caKeyPath) //nolint:gosec // our own file in the user-owned config dir
	if os.IsNotExist(err) {
		caPEM, caKey, err = newCA()
		if err != nil {
			return nil, err
		}
		if err := writeOwnerOnly(caPath, caPEM); err != nil {
			return nil, err
		}
		if err := writeOwnerOnly(caKeyPath, caKey); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	caBlock, _ := pem.Decode(caPEM)
	if caBlock == nil {
		return nil, fmt.Errorf("%s is not a PEM certificate", caPath)
	}
	ca, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", caPath, err)
	}
	caKeyBlock, _ := pem.Decode(caKey)
	if caKeyBlock == nil {
		return nil, fmt.Errorf("%s is not a PEM key", caKeyPath)
	}
	caKeyGo, err := x509.ParseECPrivateKey(caKeyBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", caKeyPath, err)
	}
	certPEM, err := os.ReadFile(certPath) //nolint:gosec // our own file in the user-owned config dir
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	keyPEM, err := os.ReadFile(keyPath) //nolint:gosec // our own file in the user-owned config dir
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	needNew := certPEM == nil || keyPEM == nil
	if !needNew {
		// Reuse the certificate while it has life left and still names
		// everything the listener will answer to; a CA the phone
		// trusted stays, only the short server certificate turns over.
		if cb, _ := pem.Decode(certPEM); cb != nil {
			old, perr := x509.ParseCertificate(cb.Bytes)
			needNew = perr != nil || time.Until(old.NotAfter) < certRenewAfter || !sameNames(old, names)
		} else {
			needNew = true
		}
	}
	if needNew && len(names) == 0 {
		return nil, fmt.Errorf("remote access needs at least one name the listener answers to")
	}
	if needNew {
		certPEM, keyPEM, err = newServerCert(ca, caKeyGo, names)
		if err != nil {
			return nil, err
		}
		if err := writeOwnerOnly(certPath, certPEM); err != nil {
			return nil, err
		}
		if err := writeOwnerOnly(keyPath, keyPEM); err != nil {
			return nil, err
		}
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("remote server certificate: %w", err)
	}
	if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(ca.Raw)
	fp := strings.ToUpper(hex.EncodeToString(sum[:]))
	var parts []string
	for i := 0; i < len(fp); i += 2 {
		parts = append(parts, fp[i:i+2])
	}
	return &remoteMaterial{Cert: cert, CAPEM: caPEM, Fingerprint: strings.Join(parts, ":")}, nil
}

func newCA() (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randSerial()
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "harness-control-center remote CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(caLifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), nil
}

// newServerCert names exactly the hosts the listener answers to
// (effectiveHosts): names become SAN DNS entries, addresses IP
// entries.
func newServerCert(ca *x509.Certificate, caKey *ecdsa.PrivateKey, names []string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randSerial()
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "harness-control-center"},
		NotBefore:    time.Now().Add(-time.Hour), // the phone's clock may be behind
		NotAfter:     time.Now().Add(certLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{},
	}
	for _, h := range names {
		if a, err := netip.ParseAddr(h); err == nil {
			ip := netipToIP(a)
			if !slices.ContainsFunc(tmpl.IPAddresses, func(x net.IP) bool { return x.Equal(ip) }) {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
			}
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), nil
}

func netipToIP(a netip.Addr) net.IP {
	return net.IP(a.AsSlice())
}

// sameNames says whether a kept certificate already covers exactly the
// addresses and names the listener will answer to.
func sameNames(cert *x509.Certificate, names []string) bool {
	wantDNS := []string{}
	wantIPs := []net.IP{}
	for _, h := range names {
		if a, err := netip.ParseAddr(h); err == nil {
			ip := netipToIP(a)
			found := false
			for _, x := range wantIPs {
				if x.Equal(ip) {
					found = true
				}
			}
			if !found {
				wantIPs = append(wantIPs, ip)
			}
		} else {
			wantDNS = append(wantDNS, h)
		}
	}
	return equalSetsStrings(cert.DNSNames, wantDNS) && equalSetsIPs(cert.IPAddresses, wantIPs)
}

func equalSetsStrings(a, b []string) bool {
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func equalSetsIPs(a, b []net.IP) bool {
	x := make([]string, len(a))
	for i, ip := range a {
		x[i] = ip.String()
	}
	y := make([]string, len(b))
	for i, ip := range b {
		y[i] = ip.String()
	}
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func randSerial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
}

// writeOwnerOnly writes private material so the file ends up 0600 even
// when it existed with wider rights before: the mode is set on the open
// descriptor, not only at creation.
func writeOwnerOnly(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // the path is ours: a name in the config dir we own
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("setting modes on %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
