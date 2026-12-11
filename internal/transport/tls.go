package transport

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
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CertFingerprint returns the normalized SHA-256 fingerprint ("sha256:<hex>") of a DER certificate.
func CertFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// LoadOrGenerateTLS loads an existing TLS keypair (explicit certPath/keyPath or persisted
// <dataDir>/tls.crt + tls.key) or generates a persistent ECDSA P-256 self-signed server certificate
// with appropriate SANs, returning the tls.Certificate and its SHA-256 fingerprint.
func LoadOrGenerateTLS(dataDir, certPath, keyPath string, extraHosts []string) (tls.Certificate, string, error) {
	if certPath != "" || keyPath != "" {
		if certPath == "" || keyPath == "" {
			return tls.Certificate{}, "", fmt.Errorf("both -tls-cert and -tls-key must be specified together")
		}
		return loadCertWithFingerprint(certPath, keyPath)
	}

	if dataDir == "" {
		return tls.Certificate{}, "", fmt.Errorf("dataDir required for auto-generated TLS certificate")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("create tls dir: %w", err)
	}
	defaultCert := filepath.Join(dataDir, "tls.crt")
	defaultKey := filepath.Join(dataDir, "tls.key")

	if _, err1 := os.Stat(defaultCert); err1 == nil {
		if _, err2 := os.Stat(defaultKey); err2 == nil {
			return loadCertWithFingerprint(defaultCert, defaultKey)
		}
	}

	if err := generateSelfSignedCert(defaultCert, defaultKey, extraHosts); err != nil {
		return tls.Certificate{}, "", err
	}
	return loadCertWithFingerprint(defaultCert, defaultKey)
}

func loadCertWithFingerprint(certPath, keyPath string) (tls.Certificate, string, error) {
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("load TLS keypair: %w", err)
	}
	if len(cert.Certificate) == 0 {
		return tls.Certificate{}, "", fmt.Errorf("TLS certificate chain is empty")
	}
	return cert, CertFingerprint(cert.Certificate[0]), nil
}

func generateSelfSignedCert(certPath, keyPath string, extraHosts []string) error {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate ECDSA key: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return fmt.Errorf("generate serial: %w", err)
	}

	hostname, _ := os.Hostname()
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Shoal Engine",
			Organization: []string{"Shoal"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(2, 0, 0), // 2-year self-signed rotation window (pinned clients also enforce NotAfter)
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	if hostname != "" && hostname != "localhost" {
		tmpl.DNSNames = append(tmpl.DNSNames, hostname)
	}

	// Include non-loopback local interface IPs and user-configured hosts as SANs.
	addHost := func(raw string) {
		h := strings.TrimSpace(raw)
		if h == "" {
			return
		}
		if splitHost, _, err := net.SplitHostPort(h); err == nil {
			h = splitHost
		}
		h = strings.Trim(h, "[]")
		if h == "" || h == "0.0.0.0" || h == "::" {
			return
		}
		if ip := net.ParseIP(h); ip != nil {
			for _, ex := range tmpl.IPAddresses {
				if ex.Equal(ip) {
					return
				}
			}
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
			return
		}
		for _, ex := range tmpl.DNSNames {
			if strings.EqualFold(ex, h) {
				return
			}
		}
		tmpl.DNSNames = append(tmpl.DNSNames, h)
	}

	for _, h := range extraHosts {
		addHost(h)
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil && !ipNet.IP.IsLinkLocalUnicast() {
				addHost(ipNet.IP.String())
			}
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return fmt.Errorf("create self-signed cert: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return fmt.Errorf("marshal EC key: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	tmpKey := fmt.Sprintf("%s.%d.tmp", keyPath, os.Getpid())
	if err := os.WriteFile(tmpKey, keyPEM, 0o600); err != nil {
		return fmt.Errorf("write tls key: %w", err)
	}
	if err := os.Rename(tmpKey, keyPath); err != nil {
		_ = os.Remove(tmpKey)
		return fmt.Errorf("install tls key: %w", err)
	}

	tmpCert := fmt.Sprintf("%s.%d.tmp", certPath, os.Getpid())
	if err := os.WriteFile(tmpCert, certPEM, 0o644); err != nil {
		return fmt.Errorf("write tls cert: %w", err)
	}
	if err := os.Rename(tmpCert, certPath); err != nil {
		_ = os.Remove(tmpCert)
		return fmt.Errorf("install tls cert: %w", err)
	}
	return nil
}
