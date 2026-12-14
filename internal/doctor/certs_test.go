package doctor

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// makeCert writes a self-signed cert valid [notBefore, notAfter] to path.
func makeCert(t *testing.T, path string, cn string, notBefore, notAfter time.Time) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(path, pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckCertsClassification(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	os.MkdirAll(filepath.Join(dir, "certs"), 0o755)
	makeCert(t, filepath.Join(dir, "certs", "valid.pem"), "localhost", now.Add(-time.Hour), now.Add(365*24*time.Hour))
	makeCert(t, filepath.Join(dir, "certs", "soon.pem"), "dev.local", now.Add(-time.Hour), now.Add(10*24*time.Hour))
	makeCert(t, filepath.Join(dir, "certs", "expired.pem"), "old.local", now.Add(-90*24*time.Hour), now.Add(-24*time.Hour))
	if err := os.WriteFile(filepath.Join(dir, "certs", "broken.pem"), []byte("not a pem at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Ignored dir: a cert under target/ must not be scanned/reported.
	os.MkdirAll(filepath.Join(dir, "target"), 0o755)
	makeCert(t, filepath.Join(dir, "target", "ignored.pem"), "ignored.local", now.Add(-90*24*time.Hour), now.Add(-24*time.Hour))

	checks := checkCerts(dir, now)
	byName := map[string]Check{}
	for _, c := range checks {
		byName[c.Name] = c
	}
	if c, ok := byName["cert certs/expired.pem"]; !ok || c.Status != "fail" {
		t.Errorf("expired cert: got %+v (present=%v), want fail", c, ok)
	}
	if c, ok := byName["cert certs/soon.pem"]; !ok || c.Status != "warn" {
		t.Errorf("soon cert: got %+v (present=%v), want warn", c, ok)
	}
	if c, ok := byName["cert certs/broken.pem"]; !ok || c.Status != "warn" {
		t.Errorf("broken cert: got %+v (present=%v), want warn", c, ok)
	}
	if _, bad := byName["cert target/ignored.pem"]; bad {
		t.Error("cert under target/ should be skipped")
	}
	// Healthy cert is folded into summary only when there are no problems;
	// here problems exist, so no summary check and no per-file valid check.
	if _, bad := byName["certificates"]; bad {
		t.Error("unexpected summary check alongside problems")
	}
	if len(checks) != 3 {
		t.Fatalf("want exactly 3 problem checks, got %d: %+v", len(checks), checks)
	}
}

func TestCheckCertsAllValidSummary(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	makeCert(t, filepath.Join(dir, "a.pem"), "a.local", now.Add(-time.Hour), now.Add(90*24*time.Hour))
	makeCert(t, filepath.Join(dir, "b.crt"), "b.local", now.Add(-time.Hour), now.Add(200*24*time.Hour))

	checks := checkCerts(dir, now)
	if len(checks) != 1 || checks[0].Name != "certificates" || checks[0].Status != "ok" {
		t.Fatalf("want single ok summary, got %+v", checks)
	}
}

func TestCheckCertsSkipsKeyOnlyPEM(t *testing.T) {
	dir := t.TempDir()
	keyOnly := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("keybytes")})
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), keyOnly, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := checkCerts(dir, time.Now()); len(got) != 0 {
		t.Fatalf("key-only PEM should produce no checks, got %+v", got)
	}
}

func TestCheckCertsNoneFound(t *testing.T) {
	if got := checkCerts(t.TempDir(), time.Now()); len(got) != 0 {
		t.Fatalf("want no checks, got %+v", got)
	}
}

func TestParseCertFileChain(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	p1 := filepath.Join(dir, "one.pem")
	p2 := filepath.Join(dir, "two.pem")
	makeCert(t, p1, "one.local", now.Add(-time.Hour), now.Add(24*time.Hour))
	makeCert(t, p2, "two.local", now.Add(-time.Hour), now.Add(24*time.Hour))
	b1, _ := os.ReadFile(p1)
	b2, _ := os.ReadFile(p2)
	chain := append(append([]byte{}, b1...), b2...)
	// Mixed with a key block: parser must skip non-CERTIFICATE blocks.
	chain = append(chain, []byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n")...)
	certs, sawPEM, err := parseCertFile(chain)
	if err != nil || len(certs) != 2 || !sawPEM {
		t.Fatalf("chain parse: %d certs sawPEM=%v err=%v", len(certs), sawPEM, err)
	}
	// Key-only PEM: sawPEM=true, zero certs, no error (caller skips it).
	keyOnly := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("keybytes")})
	certs, sawPEM, err = parseCertFile(keyOnly)
	if err != nil || len(certs) != 0 || !sawPEM {
		t.Fatalf("key-only parse: %d certs sawPEM=%v err=%v", len(certs), sawPEM, err)
	}
}
