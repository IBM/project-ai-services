package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"

	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

// ServerCertFingerprint returns the lowercase hex SHA-256 fingerprint of the
// gateway's leaf server certificate (the one presented to workers during TLS).
// Operators hand it to a new worker together with the bootstrap token so the
// worker can authenticate the gateway before sending the token.
func ServerCertFingerprint() (string, error) {
	return certFileFingerprint(filepath.Join(workerconstants.GatewayPKIDir, "server.crt"))
}

// certFileFingerprint returns the SHA-256 fingerprint of the first certificate
// in the PEM file at path.
func certFileFingerprint(path string) (string, error) {
	certPEM, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}

	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", fmt.Errorf("decode %s: not a PEM certificate", path)
	}

	sum := sha256.Sum256(block.Bytes)

	return hex.EncodeToString(sum[:]), nil
}
