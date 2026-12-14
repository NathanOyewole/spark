package doctor

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// --- local certificate expiry scan (PEM/DER files in the project tree)

var certExts = map[string]bool{
	".pem": true, ".crt": true, ".cer": true, ".cert": true, ".der": true,
}

// Dirs never descended into while looking for certs.
var certSkipDirs = map[string]bool{
	".git": true, "target": true, "node_modules": true, ".venv": true,
	"venv": true, ".cache": true, "__pycache__": true,
}

const (
	certWarnDays  = 30
	maxCertFileMB = 2
)

type certFinding struct {
	rel    string
	name   string // CN or first DNS SAN
	status string // ok | warn | fail | unparseable
	detail string
	expiry time.Time
}

// parseCertFile extracts every x509 certificate from PEM (possibly chained
// / mixed with keys) or DER content. sawPEM reports whether any PEM block
// was found: a key-only .pem (sawPEM=true, zero certs, nil error) is not a
// certificate file and callers should skip it silently.
func parseCertFile(data []byte) (certs []*x509.Certificate, sawPEM bool, err error) {
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		sawPEM = true
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, perr := x509.ParseCertificate(block.Bytes)
		if perr != nil {
			return certs, sawPEM, perr
		}
		certs = append(certs, c)
	}
	if sawPEM {
		return certs, sawPEM, nil
	}
	// No PEM found: try DER.
	c, perr := x509.ParseCertificate(data)
	if perr != nil {
		return certs, sawPEM, perr
	}
	return append(certs, c), sawPEM, nil
}

func certDisplayName(c *x509.Certificate) string {
	if c.Subject.CommonName != "" {
		return c.Subject.CommonName
	}
	if len(c.DNSNames) > 0 {
		return c.DNSNames[0]
	}
	return "(no CN/SAN)"
}

func classifyCert(now time.Time, c *x509.Certificate) (status, detail string) {
	name := certDisplayName(c)
	switch {
	case now.Before(c.NotBefore):
		return "fail", fmt.Sprintf("%s is not valid until %s", name, c.NotBefore.Format("2006-01-02"))
	case now.After(c.NotAfter):
		days := int(now.Sub(c.NotAfter).Hours() / 24)
		return "fail", fmt.Sprintf("%s expired %s (%d day(s) ago)", name, c.NotAfter.Format("2006-01-02"), days)
	case c.NotAfter.Sub(now) <= certWarnDays*24*time.Hour:
		days := int(c.NotAfter.Sub(now).Hours() / 24)
		return "warn", fmt.Sprintf("%s expires %s (in %d day(s))", name, c.NotAfter.Format("2006-01-02"), days)
	default:
		days := int(c.NotAfter.Sub(now).Hours() / 24)
		return "ok", fmt.Sprintf("%s expires %s (in %d day(s))", name, c.NotAfter.Format("2006-01-02"), days)
	}
}

// scanCerts walks dir (skipping heavy dirs) and classifies every cert file.
func scanCerts(dir string, now time.Time) []certFinding {
	var findings []certFinding
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != dir && certSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !certExts[strings.ToLower(filepath.Ext(d.Name()))] {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxCertFileMB<<20 {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			rel = path
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		certs, sawPEM, perr := parseCertFile(data)
		if sawPEM && len(certs) == 0 && perr == nil {
			return nil // key-only PEM etc. — not a certificate file
		}
		if perr != nil || len(certs) == 0 {
			findings = append(findings, certFinding{rel: rel, status: "unparseable",
				name: "unparseable", detail: "no parseable X.509 certificate found"})
			return nil
		}
		// Worst status in the file wins; detail from that cert.
		worst := certFinding{rel: rel, status: "ok"}
		for _, c := range certs {
			st, det := classifyCert(now, c)
			f := certFinding{rel: rel, name: certDisplayName(c), status: st, detail: det, expiry: c.NotAfter}
			if rank(st) > rank(worst.status) {
				worst = f
			}
		}
		findings = append(findings, worst)
		return nil
	})
	return findings
}

func rank(status string) int {
	switch status {
	case "fail":
		return 3
	case "warn":
		return 2
	case "unparseable":
		return 2
	default:
		return 1
	}
}

func checkCerts(dir string, now time.Time) []Check {
	findings := scanCerts(dir, now)
	if len(findings) == 0 {
		return nil
	}
	var checks []Check
	healthy := 0
	var earliest *certFinding
	for i := range findings {
		f := findings[i]
		switch f.status {
		case "ok":
			healthy++
			if earliest == nil || f.expiry.Before(earliest.expiry) {
				cp := f
				earliest = &cp
			}
		default:
			status := f.status
			if status == "unparseable" {
				status = "warn"
			}
			hint := "renew or replace this certificate"
			if f.status == "unparseable" {
				hint = "check the file really contains a PEM/DER certificate"
			}
			checks = append(checks, Check{Name: "cert " + f.rel, Status: status, Detail: f.detail, Hint: hint})
		}
	}
	if healthy > 0 && len(checks) == 0 {
		detail := fmt.Sprintf("%d certificate file(s) checked, all valid", healthy)
		if earliest != nil {
			detail += fmt.Sprintf(" — earliest expiry %s", earliest.expiry.Format("2006-01-02"))
		}
		checks = append(checks, Check{Name: "certificates", Status: "ok", Detail: detail})
	}
	return checks
}
