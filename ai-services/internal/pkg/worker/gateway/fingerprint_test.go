package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

func TestCertFileFingerprint(t *testing.T) {
	caKey, caCert, _, err := generateCA()
	require.NoError(t, err)

	_, srvDER, err := generateServerCert(caCert, caKey, []string{"gateway.example.com"})
	require.NoError(t, err)

	dir := t.TempDir()
	good := filepath.Join(dir, "server.crt")
	require.NoError(t, os.WriteFile(good, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), 0o600))

	t.Run("equals SHA-256 of the DER certificate a worker sees in the handshake", func(t *testing.T) {
		sum := sha256.Sum256(srvDER)

		got, err := certFileFingerprint(good)
		require.NoError(t, err)
		assert.Equal(t, hex.EncodeToString(sum[:]), got)
	})

	t.Run("missing file", func(t *testing.T) {
		_, err := certFileFingerprint(filepath.Join(dir, "absent.crt"))
		require.Error(t, err)
	})

	t.Run("not a certificate", func(t *testing.T) {
		bad := filepath.Join(dir, "bad.crt")
		require.NoError(t, os.WriteFile(bad, []byte("not pem"), 0o600))

		_, err := certFileFingerprint(bad)
		require.Error(t, err)
	})

	t.Run("wrong PEM type", func(t *testing.T) {
		wrong := filepath.Join(dir, "key.pem")
		require.NoError(t, os.WriteFile(wrong, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte{1}}), 0o600))

		_, err := certFileFingerprint(wrong)
		require.Error(t, err)
	})
}

// The gateway writes its certificates under public/ (see writePKIFiles). The fingerprint must be read
// from there, and must equal what a worker sees in the TLS handshake.
func TestServerCertFingerprint_MatchesGatewayPKILayout(t *testing.T) {
	ctx := context.Background()
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")
	t.Setenv("DOMAIN_SUFFIX", "example.com")

	t.Run("freshly generated PKI keeps server.crt under public/", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(workerconstants.GatewayPKIDirEnv, dir)

		pki, err := loadOrGeneratePKI(ctx, dir, types.RuntimeTypePodman)
		require.NoError(t, err)

		_, err = os.Stat(filepath.Join(dir, "server.crt"))
		require.True(t, os.IsNotExist(err), "server.crt must not be at the PKI root")

		sum := sha256.Sum256(pki.serverCert.Certificate[0])

		got, err := ServerCertFingerprint()
		require.NoError(t, err)
		assert.Equal(t, hex.EncodeToString(sum[:]), got)
	})

	t.Run("legacy layout with server.crt at the PKI root", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(workerconstants.GatewayPKIDirEnv, dir)

		caKey, caCert, caDER, err := generateCA()
		require.NoError(t, err)

		_, srvDER, err := generateServerCert(caCert, caKey, []string{"gateway.example.com"})
		require.NoError(t, err)

		require.NoError(t, os.WriteFile(filepath.Join(dir, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "server.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), 0o600))

		sum := sha256.Sum256(srvDER)

		got, err := ServerCertFingerprint()
		require.NoError(t, err)
		assert.Equal(t, hex.EncodeToString(sum[:]), got)
	})

	t.Run("no PKI yet", func(t *testing.T) {
		t.Setenv(workerconstants.GatewayPKIDirEnv, t.TempDir())

		_, err := ServerCertFingerprint()
		require.Error(t, err)
	})
}
