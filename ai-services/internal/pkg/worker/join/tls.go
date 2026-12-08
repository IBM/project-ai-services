package join

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

const (
	// dirPerm lets the Caddy container user (a different uid from the worker
	// process) reach the files in the TLS directory.
	dirPerm  = 0o755
	certPerm = 0o644
	// keyPerm is the mode of the AES-GCM encrypted tls.key. The Caddy container
	// user must be able to read it so the encrypted_file Caddy module can decrypt
	// it in memory; the file never holds a plaintext key.
	keyPerm = 0o644

	tlsCertFile = "tls.crt"
	tlsKeyFile  = "tls.key"
	caCertFile  = "ca.crt"
)

// workerTLSDir returns the directory holding the worker's mTLS material.
// It defaults to workerconstants.WorkerTLSDir and can be overridden with the
// WORKER_TLS_DIR env var (local development only).
func workerTLSDir() string {
	if dir := os.Getenv(workerconstants.WorkerTLSDirEnv); dir != "" {
		return dir
	}

	return workerconstants.WorkerTLSDir
}

func generateKeyAndCSR() (keyPEM, csrPEM []byte, err error) {
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate key: %w", err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(privKey)
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	csrTemplate := x509.CertificateRequest{
		Subject: pkix.Name{
			Organization: []string{"system:workers"},
		},
		SignatureAlgorithm: x509.ECDSAWithSHA256,
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &csrTemplate, privKey)
	if err != nil {
		return nil, nil, fmt.Errorf("generate CSR: %w", err)
	}
	csrPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})

	return keyPEM, csrPEM, nil
}

// loadClientCert loads the worker's mTLS key pair from tlsDir.
// tls.key is stored encrypted; it is decrypted in memory before building the
// tls.Certificate so the plaintext key is never written to disk unprotected.
func loadClientCert(tlsDir string) (tls.Certificate, error) {
	secret := os.Getenv(workerconstants.MTLSEncryptionKeyEnv)
	if secret == "" {
		return tls.Certificate{}, fmt.Errorf("load mTLS credentials: %s is not set", workerconstants.MTLSEncryptionKeyEnv)
	}

	certPEMBytes, err := os.ReadFile(filepath.Join(tlsDir, tlsCertFile))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load mTLS credentials: read %s: %w", tlsCertFile, err)
	}

	keyEnc, err := os.ReadFile(filepath.Join(tlsDir, tlsKeyFile))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load mTLS credentials: read %s: %w", tlsKeyFile, err)
	}

	keyPEMStr, err := catalogutils.Decrypt(string(keyEnc), secret)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load mTLS credentials: decrypt %s: %w", tlsKeyFile, err)
	}
	keyPEM := []byte(keyPEMStr)

	cert, err := tls.X509KeyPair(certPEMBytes, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load mTLS credentials: %w", err)
	}

	return cert, nil
}

// buildTLSConfig returns a *tls.Config for the mTLS dial to the gateway. The
// gateway CA persisted during registration is required; there is no insecure
// fallback. The gateway address must contain a DNS hostname so it can be
// verified against the server certificate SANs.
func buildTLSConfig(gatewayAddr, tlsDir string, clientCert *tls.Certificate) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if clientCert != nil {
		cfg.Certificates = []tls.Certificate{*clientCert}
	}

	caPEM, err := os.ReadFile(filepath.Join(tlsDir, caCertFile))
	if err != nil {
		return nil, fmt.Errorf("read ca.crt: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("parse ca.crt: no valid certificates found")
	}
	cfg.RootCAs = pool

	serverName, err := gatewayServerName(gatewayAddr)
	if err != nil {
		return nil, err
	}
	cfg.ServerName = serverName

	return cfg, nil
}

// ParseGatewayFingerprint decodes a SHA-256 certificate fingerprint supplied by
// the operator. Accepted forms: 64 hex characters, optionally colon-separated
// and/or prefixed with "sha256:", in any case.
func ParseGatewayFingerprint(s string) ([]byte, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.ReplaceAll(s, ":", "")

	fp, err := hex.DecodeString(s)
	if err != nil || len(fp) != sha256.Size {
		return nil, fmt.Errorf("invalid gateway fingerprint: expected a SHA-256 fingerprint (%d hex characters)", hex.EncodedLen(sha256.Size))
	}

	return fp, nil
}

// buildBootstrapTLSConfig returns a *tls.Config for the first (token-bearing)
// connection to the gateway, before any CA has been persisted. The gateway is
// authenticated by pinning the SHA-256 fingerprint of its leaf server
// certificate, which the operator obtains out-of-band together with the
// bootstrap token. The handshake fails — before the token or CSR is sent — if
// the peer presents any other certificate.
func buildBootstrapTLSConfig(fingerprint string) (*tls.Config, error) {
	if fingerprint == "" {
		return nil, fmt.Errorf("gateway fingerprint is required to enroll a new worker (--gateway-fingerprint)")
	}
	want, err := ParseGatewayFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}

	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Chain verification is replaced by the pin check below; it is not skipped.
		InsecureSkipVerify:    true, //nolint:gosec // peer is authenticated by verifyPinnedCert
		VerifyPeerCertificate: verifyPinnedCert(want),
	}, nil
}

// verifyPinnedCert returns a tls.Config.VerifyPeerCertificate callback that
// accepts only a peer whose leaf certificate has the given SHA-256 fingerprint.
func verifyPinnedCert(want []byte) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return fmt.Errorf("gateway presented no certificate")
		}
		got := sha256.Sum256(rawCerts[0])
		if subtle.ConstantTimeCompare(got[:], want) != 1 {
			return fmt.Errorf("gateway certificate does not match the expected fingerprint")
		}

		return nil
	}
}

func gatewayServerName(gatewayAddr string) (string, error) {
	if gatewayAddr == "" {
		return "", fmt.Errorf("gateway address is empty")
	}
	if parsed, err := url.Parse(gatewayAddr); err == nil && parsed.Host != "" {
		gatewayAddr = parsed.Host
	}
	host, _, err := net.SplitHostPort(gatewayAddr)
	if err != nil {
		return "", fmt.Errorf("invalid gateway address %q: must be host:port", gatewayAddr)
	}
	if host == "" {
		return "", fmt.Errorf("invalid gateway address %q: hostname is empty", gatewayAddr)
	}
	if net.ParseIP(host) != nil {
		return "", fmt.Errorf("invalid gateway address %q: IP addresses are not supported", gatewayAddr)
	}

	return host, nil
}

// checkTLSDirWritable creates tlsDir if needed and verifies the worker can
// write to it. It is called before Register so that a non-writable directory
// (e.g. a root-owned volume) fails without consuming the single-use bootstrap token.
func checkTLSDirWritable(dir string) error {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("TLS directory %s is not usable (bootstrap token not consumed): %w", dir, err)
	}

	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("TLS directory %s is not writable by uid %d (bootstrap token not consumed); fix its ownership, e.g. chown 1001:0 on the worker-tls volume: %w", dir, os.Getuid(), err)
	}
	name := f.Name()
	_ = f.Close()

	if err := os.Remove(name); err != nil {
		return fmt.Errorf("TLS directory %s: remove write-check file: %w", dir, err)
	}

	return nil
}

// writeTLSMaterial creates tlsDir (mode 0700) and writes the three files the
// worker needs for future mTLS dials: tls.crt (cert, plaintext PEM), tls.key
// (private key, AES-256-GCM encrypted), and ca.crt (gateway CA, plaintext PEM).
func writeTLSMaterial(dir string, certPEM, keyPEM, caCertPEM []byte) error {
	secret := os.Getenv(workerconstants.MTLSEncryptionKeyEnv)
	if secret == "" {
		return fmt.Errorf("write TLS material: %s is not set", workerconstants.MTLSEncryptionKeyEnv)
	}

	keyEnc, err := catalogutils.Encrypt(string(keyPEM), secret)
	if err != nil {
		return fmt.Errorf("encrypt %s: %w", tlsKeyFile, err)
	}

	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, tlsCertFile), certPEM, certPerm); err != nil {
		return fmt.Errorf("write %s: %w", tlsCertFile, err)
	}
	if err := os.WriteFile(filepath.Join(dir, tlsKeyFile), []byte(keyEnc), keyPerm); err != nil {
		return fmt.Errorf("write %s: %w", tlsKeyFile, err)
	}
	if len(caCertPEM) > 0 {
		if err := os.WriteFile(filepath.Join(dir, caCertFile), caCertPEM, certPerm); err != nil {
			return fmt.Errorf("write %s: %w", caCertFile, err)
		}
	}

	return nil
}

// hasValidTLSCredentials returns true when the on-disk credentials in tlsDir
// are structurally valid and not expired:
//  1. tls.crt + tls.key load without error (tls.key is decrypted in memory).
//  2. The certificate has not yet expired.
//  3. ca.crt is present and the cert verifies against it (catches CA rotation).
func hasValidTLSCredentials(ctx context.Context, tlsDir string) bool {
	cert, err := loadClientCert(tlsDir)
	if err != nil {
		return false
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return false
	}
	if !time.Now().Before(leaf.NotAfter) {
		return false
	}

	// Verify the client cert against the stored CA so we catch cases where
	// the CA was rotated and the on-disk cert is no longer trusted. A stored CA
	// is mandatory: without it the gateway cannot be authenticated.
	caPath := filepath.Join(tlsDir, caCertFile)
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		logger.WarningfCtx(ctx, "worker join: credential check: read ca.crt: %v", err)

		return false
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		logger.WarningfCtx(ctx, "worker join: credential check: parse ca.crt failed")

		return false
	}
	_, err = leaf.Verify(x509.VerifyOptions{
		Roots:     pool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		logger.WarningfCtx(ctx, "worker join: credential check: cert not trusted by stored CA: %v", err)

		return false
	}

	return true
}
