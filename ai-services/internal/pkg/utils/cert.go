package utils

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
)

const (
	// wildcardPrefix is the prefix used for wildcard domain certificates.
	wildcardPrefix = "*."
	// caddyAPITimeout is the timeout duration for Caddy API requests.
	caddyAPITimeout = 10 * time.Second
)

// LoadFilesEntry represents a single certificate/key pair entry in Caddy's load_files configuration.
type LoadFilesEntry struct {
	Certificate string `json:"certificate"`
	Key         string `json:"key"`
}

// CertResponse represents the response from Caddy's /config/apps/tls/certificates endpoint.
type CertResponse struct {
	LoadFiles []LoadFilesEntry `json:"load_files"`
}

// ComputeDomainSuffix resolves the domain suffix used for certificate and routing
// configuration. Priority: cert domain > custom domain name > hostIP.nip.io.
func ComputeDomainSuffix(sslCertPath, sslKeyPath, domainName string) (string, error) {
	if sslCertPath != "" && sslKeyPath != "" {
		extracted, err := ExtractDomainFromCertificate(sslCertPath)
		if err != nil {
			return "", fmt.Errorf("failed to extract domain from certificate: %w", err)
		}

		return extracted, nil
	}

	if domainName != "" {
		return domainName, nil
	}

	hostIP, err := GetHostIP()
	if err != nil {
		return "", fmt.Errorf("failed to get host IP for domain suffix: %w", err)
	}

	return fmt.Sprintf("%s.nip.io", hostIP), nil
}

// ValidateDomainUnchanged validates that the domain hasn't changed from the existing configuration.
func ValidateDomainUnchanged(existingDomain string, sslCertPath, sslKeyPath string) error {
	// Compute the current domain configuration based on the provided SSL certificates
	// This uses the same logic as initial configuration
	currentDomainSuffix, err := ComputeDomainSuffix(sslCertPath, sslKeyPath, "")
	if err != nil {
		return fmt.Errorf("failed to compute current domain: %w", err)
	}

	// Compare existing domain with current domain
	if existingDomain != currentDomainSuffix {
		return fmt.Errorf("domain change detected: existing=%s, current=%s. Domain changes are not allowed during reset-certificate. Please uninstall the catalog deployment and re-run configure with the new domain", existingDomain, currentDomainSuffix)
	}

	return nil
}

// ValidateSSLFlags is the shared entry-point for SSL flag validation used by
// commands that accept --ssl-cert, --ssl-key, and --domain-name. It:
//   - is a no-op when both paths are empty,
//   - returns an error when only one of the pair is set,
//   - prints a warning to stderr when a domain name is also supplied (it is
//     ignored in favour of the domain embedded in the certificate),
//   - validates file existence, cert/key pair match, and wildcard SAN.
func ValidateSSLFlags(certPath, keyPath, domainName string) error {
	if certPath == "" && keyPath == "" {
		return nil
	}

	if err := checkSSLFlagsPaired(certPath, keyPath); err != nil {
		return err
	}

	warnIfBothCertAndDomainProvided(certPath, keyPath, domainName)

	return validateSSLCertificates(certPath, keyPath)
}

// checkSSLFlagsPaired returns an error when only one of --ssl-cert / --ssl-key
// is provided; both must be supplied together or neither.
func checkSSLFlagsPaired(certPath, keyPath string) error {
	if (certPath != "" && keyPath == "") || (certPath == "" && keyPath != "") {
		return fmt.Errorf("--ssl-cert and --ssl-key must be used together")
	}

	return nil
}

// warnIfBothCertAndDomainProvided prints a stderr warning when the caller
// supplies both a certificate and a custom domain name. The domain is ignored
// because it will be extracted from the certificate instead.
func warnIfBothCertAndDomainProvided(certPath, keyPath, domainName string) {
	if certPath != "" && keyPath != "" && domainName != "" {
		fmt.Fprintf(os.Stderr, "Warning: Both SSL certificate and --domain-name provided. "+
			"The domain from the certificate will be used, and --domain-name will be ignored.\n\n")
	}
}

// validateSSLCertificates runs file-existence, key-pair match, and wildcard-SAN
// checks against the provided certificate and key paths.
func validateSSLCertificates(certPath, keyPath string) error {
	if err := validateCertificateFiles(certPath, keyPath); err != nil {
		return fmt.Errorf("certificate validation failed: %w", err)
	}

	if err := validateCertificateKeyPair(certPath, keyPath); err != nil {
		return fmt.Errorf("certificate and key validation failed: %w", err)
	}

	if err := validateWildcardCertificate(certPath); err != nil {
		return fmt.Errorf("wildcard certificate validation failed: %w", err)
	}

	return nil
}

// validateCertificateFiles verifies that certificate and key files exist and are readable.
func validateCertificateFiles(certPath, keyPath string) error {
	// Validate paths are not empty (fail-fast)
	if certPath == "" {
		return fmt.Errorf("certificate path is empty")
	}
	if keyPath == "" {
		return fmt.Errorf("key path is empty")
	}

	// Validate certificate file
	if err := validateFilePath(certPath, "certificate"); err != nil {
		return err
	}

	// Validate key file
	return validateFilePath(keyPath, "key")
}

// validateFilePath checks if a file exists and is accessible.
func validateFilePath(path, fileType string) error {
	fileInfo, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%s file does not exist: %s", fileType, path)
		}

		return fmt.Errorf("cannot access %s file: %w", fileType, err)
	}

	if fileInfo.IsDir() {
		return fmt.Errorf("%s path is a directory, not a file: %s", fileType, path)
	}

	return nil
}

// LoadCertificate reads and parses a PEM-encoded certificate file.
func LoadCertificate(certPath string) (*x509.Certificate, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read certificate file: %w", err)
	}

	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block from certificate")
	}

	if block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("PEM block is not a certificate (type: %s)", block.Type)
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse certificate: %w", err)
	}

	return cert, nil
}

// ValidateCertificateKeyPair verifies that a certificate and private key match.
func validateCertificateKeyPair(certPath, keyPath string) error {
	// Load the certificate and key pair
	_, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return fmt.Errorf("failed to load certificate with given key: %w", err)
	}

	return nil
}

// ValidateWildcardCertificate checks if a certificate contains a wildcard SAN entry.
func validateWildcardCertificate(certPath string) error {
	cert, err := LoadCertificate(certPath)
	if err != nil {
		return err
	}

	// Check Subject Alternative Names (SANs)
	hasWildcard := false
	for _, san := range cert.DNSNames {
		if strings.HasPrefix(san, wildcardPrefix) {
			hasWildcard = true

			break
		}
	}

	if !hasWildcard {
		return fmt.Errorf("certificate does not contain a wildcard SAN entry (e.g., %sexample.com)", wildcardPrefix)
	}

	return nil
}

// ExtractDomainFromCertificate extracts the base domain from a wildcard certificate.
// For wildcard certificates (*.example.com), it returns the base domain (example.com).
// This function assumes the certificate has already been validated (including wildcard check)
// by ValidateWildcardCertificate before calling this function.
func ExtractDomainFromCertificate(certPath string) (string, error) {
	cert, err := LoadCertificate(certPath)
	if err != nil {
		return "", err
	}

	// Check Subject Alternative Names (SANs) for wildcard domains
	// Certificate is pre-validated, so we know a wildcard exists
	for _, san := range cert.DNSNames {
		if strings.HasPrefix(san, wildcardPrefix) {
			// Extract base domain from wildcard (*.example.com → example.com)
			domain := strings.TrimPrefix(san, wildcardPrefix)
			if domain != "" {
				return domain, nil
			}
		}
	}

	// Check Common Name for wildcard as fallback
	if cert.Subject.CommonName != "" && strings.HasPrefix(cert.Subject.CommonName, wildcardPrefix) {
		domain := strings.TrimPrefix(cert.Subject.CommonName, wildcardPrefix)
		if domain != "" {
			return domain, nil
		}
	}

	// This should not happen if certificate was properly validated
	return "", fmt.Errorf("failed to extract domain from certificate")
}

// LoadUserCertificates validates staged certificate files on the host and updates Caddy to load them from container-visible paths.
func LoadUserCertificates(hostCertPath, hostKeyPath, caddyCertPath, caddyKeyPath, adminURL string) error {
	// Read and parse staged host-side certificate files
	_, keyBytes, cert, err := ReadAndParseCertificates(hostCertPath, hostKeyPath)
	if err != nil {
		return err
	}

	// Validate certificate
	if err := validateCertificateForLoading(cert, keyBytes); err != nil {
		return err
	}

	// Load into Caddy using container-visible mounted file paths
	if err := loadCertificatesIntoCaddy(caddyCertPath, caddyKeyPath, adminURL); err != nil {
		return err
	}

	return nil
}

// ReadAndParseCertificates reads and parses certificate and key files.
func ReadAndParseCertificates(certPath, keyPath string) ([]byte, []byte, *x509.Certificate, error) {
	certBytes, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to read certificate: %w", err)
	}

	keyBytes, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to read private key: %w", err)
	}

	certBlock, _ := pem.Decode(certBytes)
	if certBlock == nil {
		return nil, nil, nil, fmt.Errorf("failed to decode certificate PEM")
	}

	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to parse certificate: %w", err)
	}

	return certBytes, keyBytes, cert, nil
}

// validateCertificateForLoading validates certificate for loading into Caddy.
func validateCertificateForLoading(cert *x509.Certificate, keyBytes []byte) error {
	if err := checkWildcardSAN(cert); err != nil {
		return err
	}

	if err := checkCertificateExpiry(cert); err != nil {
		return err
	}

	return verifyKeyPairMatch(cert, keyBytes)
}

// checkWildcardSAN verifies certificate has wildcard SAN entry.
func checkWildcardSAN(cert *x509.Certificate) error {
	for _, dnsName := range cert.DNSNames {
		if strings.HasPrefix(dnsName, wildcardPrefix) {
			return nil
		}
	}

	return fmt.Errorf("certificate must contain wildcard SAN entry (e.g., %sexample.com)", wildcardPrefix)
}

// checkCertificateExpiry validates certificate is not expired.
func checkCertificateExpiry(cert *x509.Certificate) error {
	now := time.Now()
	if now.Before(cert.NotBefore) {
		return fmt.Errorf("certificate is not yet valid (valid from: %s)", cert.NotBefore)
	}

	if now.After(cert.NotAfter) {
		return fmt.Errorf("certificate has expired (expired on: %s)", cert.NotAfter)
	}

	return nil
}

// verifyKeyPairMatch verifies private key matches certificate public key.
func verifyKeyPairMatch(cert *x509.Certificate, keyBytes []byte) error {
	keyBlock, _ := pem.Decode(keyBytes)
	if keyBlock == nil {
		return fmt.Errorf("failed to decode private key PEM")
	}

	privateKey, err := parsePrivateKey(keyBlock.Bytes)
	if err != nil {
		return err
	}

	return matchPublicPrivateKeys(cert.PublicKey, privateKey)
}

// parsePrivateKey parses private key in multiple formats.
// Tries PKCS8 first (universal format supporting RSA, ECDSA, Ed25519),
// then falls back to format-specific parsers (SEC1 for EC, PKCS1 for RSA).
func parsePrivateKey(keyData []byte) (interface{}, error) {
	// Try PKCS8 first - supports all modern key types (RSA, ECDSA, Ed25519)
	privateKey, err := x509.ParsePKCS8PrivateKey(keyData)
	if err == nil {
		return privateKey, nil
	}

	// Try SEC1 format for EC keys (generated by openssl ecparam)
	ecKey, ecErr := x509.ParseECPrivateKey(keyData)
	if ecErr == nil {
		return ecKey, nil
	}

	// Try PKCS1 format for RSA keys (legacy format)
	rsaKey, rsaErr := x509.ParsePKCS1PrivateKey(keyData)
	if rsaErr == nil {
		return rsaKey, nil
	}

	// Return error listing supported formats
	return nil, fmt.Errorf("failed to parse private key: supported formats are PKCS#8 (RSA, ECDSA, Ed25519), SEC1 (EC), and PKCS#1 (RSA)")
}

// matchPublicPrivateKeys verifies public and private keys match using the crypto.Signer interface.
// This generic approach works with all key types (RSA, ECDSA, Ed25519, etc.) without
// requiring type-specific logic.
func matchPublicPrivateKeys(publicKey, privateKey interface{}) error {
	// Verify the private key implements crypto.Signer interface
	signer, ok := privateKey.(crypto.Signer)
	if !ok {
		return fmt.Errorf("private key does not implement crypto.Signer interface")
	}

	// Get the public key from the private key
	signerPubKey := signer.Public()

	// Define interface for types that support Equal method
	type equalable interface {
		Equal(crypto.PublicKey) bool
	}

	// Compare the public keys using the Equal method
	if eq, ok := signerPubKey.(equalable); ok {
		if !eq.Equal(publicKey) {
			return fmt.Errorf("private key does not match certificate public key")
		}

		return nil
	}

	return fmt.Errorf("unable to compare public keys: public key type does not support Equal method")
}

// loadCertificatesIntoCaddy updates the live Caddy config to load mounted certificate files.
func loadCertificatesIntoCaddy(certPath, keyPath, adminURL string) error {
	payload := map[string]any{
		"load_files": []map[string]string{
			{
				"certificate": filepath.ToSlash(certPath),
				"key":         filepath.ToSlash(keyPath),
			},
		},
	}

	client := resty.New().SetTimeout(caddyAPITimeout)
	// Target /config/apps/tls/certificates specifically so that we do not overwrite
	// apps.tls.automation (which contains get_certificate for encrypted_file).
	endpoint := adminURL + "/config/apps/tls/certificates"
	resp, err := client.R().
		SetHeader("Content-Type", "application/json").
		SetBody(payload).
		Patch(endpoint)
	if err != nil {
		return fmt.Errorf("failed to load certificates: %w", err)
	}

	if resp.IsError() {
		// If PATCH was not accepted on an uninitialized certificates key, try PUT/POST
		putResp, putErr := client.R().
			SetHeader("Content-Type", "application/json").
			SetBody(payload).
			Put(endpoint)
		if putErr != nil {
			return fmt.Errorf("failed to load certificates: %w", putErr)
		}
		if putResp.IsError() {
			return fmt.Errorf("caddy returned error (status %d): %s", putResp.StatusCode(), putResp.String())
		}
	}

	return restrictPrivateIngressCert(adminURL)
}

// restrictPrivateIngressCert stops loaded certificates (such as a custom
// wildcard) from being served on the private mTLS listener. No loaded
// certificate has this tag, so Caddy falls back to the encrypted_file module.
func restrictPrivateIngressCert(adminURL string) error {
	client := resty.New().SetTimeout(caddyAPITimeout)
	body := map[string]any{
		"any_tag": []string{"internal_gateway"},
	}

	endpoint := adminURL + "/config/apps/http/servers/private_mtls_ingress/tls_connection_policies/0/certificate_selection"

	resp, err := client.R().
		SetHeader("Content-Type", "application/json").
		SetBody(body).
		Put(endpoint)
	if err != nil {
		return fmt.Errorf("failed to restrict private ingress certificate: %w", err)
	}

	if resp.IsError() {
		// If PUT was not accepted on an uninitialized key, try POST
		postResp, postErr := client.R().
			SetHeader("Content-Type", "application/json").
			SetBody(body).
			Post(endpoint)
		if postErr != nil {
			return fmt.Errorf("failed to restrict private ingress certificate: %w", postErr)
		}
		if postResp.IsError() && postResp.StatusCode() != http.StatusConflict {
			return fmt.Errorf("caddy returned error configuring certificate selection (status %d): %s", postResp.StatusCode(), postResp.String())
		}
	}

	return nil
}

// GetCaddyCertificates queries the Caddy Admin API and returns the current TLS certificates configuration.
func GetCaddyCertificates(ctx context.Context, adminURL string) (*CertResponse, error) {
	var result CertResponse
	client := resty.New().SetTimeout(caddyAPITimeout)
	resp, err := client.R().
		SetResult(&result).
		Get(adminURL + "/config/apps/tls/certificates")
	if err != nil {
		return nil, fmt.Errorf("failed to query Caddy certificates config: %w", err)
	}
	if resp.IsError() {
		return nil, fmt.Errorf("caddy returned error (status %d): %s", resp.StatusCode(), resp.String())
	}

	return &result, nil
}

// Made with Bob
