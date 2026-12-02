package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
