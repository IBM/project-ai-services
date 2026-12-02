package join

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	workertypes "github.com/project-ai-services/ai-services/internal/pkg/worker/types"
)

// hexSHA256 returns the lowercase hex SHA-256 of b.
func hexSHA256(b []byte) string {
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
}

// testServerCert returns a self-signed TLS server certificate for localhost, its
// PEM encoding, and its SHA-256 fingerprint (lowercase hex).
func testServerCert(t *testing.T) (cert tls.Certificate, certPEM []byte, fingerprint string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "gateway"},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	sum := sha256.Sum256(der)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		hex.EncodeToString(sum[:])
}

// handshake runs a TLS handshake of client against a server presenting serverCert
// and returns the client-side error.
func handshake(t *testing.T, serverCert tls.Certificate, clientCfg *tls.Config) error {
	t.Helper()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{serverCert}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.(*tls.Conn).Handshake()
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	defer conn.Close()

	clientCfg = clientCfg.Clone()
	if clientCfg.ServerName == "" {
		clientCfg.ServerName = "localhost"
	}

	return tls.Client(conn, clientCfg).Handshake()
}

func TestParseGatewayFingerprint(t *testing.T) {
	valid := strings.Repeat("ab", sha256.Size)
	colon := strings.TrimSuffix(strings.Repeat("AB:", sha256.Size), ":")

	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"plain hex", valid, false},
		{"uppercase colon separated", colon, false},
		{"sha256 prefix", "sha256:" + valid, false},
		{"surrounding whitespace", "  " + valid + "\n", false},
		{"empty", "", true},
		{"too short", "abcd", true},
		{"too long", valid + "00", true},
		{"not hex", strings.Repeat("zz", sha256.Size), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseGatewayFingerprint(tt.in)
			if tt.wantErr {
				require.Error(t, err)

				return
			}
			require.NoError(t, err)
			assert.Len(t, got, sha256.Size)
		})
	}
}

func TestBuildBootstrapTLSConfig_RequiresFingerprint(t *testing.T) {
	_, err := buildBootstrapTLSConfig("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fingerprint is required")

	_, err = buildBootstrapTLSConfig("not-a-fingerprint")
	require.Error(t, err)
}

func TestBuildBootstrapTLSConfig_PinnedHandshake(t *testing.T) {
	serverCert, _, fingerprint := testServerCert(t)

	t.Run("matching fingerprint is accepted", func(t *testing.T) {
		cfg, err := buildBootstrapTLSConfig(fingerprint)
		require.NoError(t, err)
		require.NoError(t, handshake(t, serverCert, cfg))
	})

	t.Run("matching fingerprint in colon/uppercase form is accepted", func(t *testing.T) {
		cfg, err := buildBootstrapTLSConfig("sha256:" + strings.ToUpper(fingerprint))
		require.NoError(t, err)
		require.NoError(t, handshake(t, serverCert, cfg))
	})

	t.Run("different certificate is rejected during the handshake", func(t *testing.T) {
		attackerCert, _, _ := testServerCert(t)

		cfg, err := buildBootstrapTLSConfig(fingerprint)
		require.NoError(t, err)

		err = handshake(t, attackerCert, cfg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not match the expected fingerprint")
	})
}

func TestVerifyPinnedCert_NoCertificate(t *testing.T) {
	err := verifyPinnedCert(make([]byte, sha256.Size))(nil, nil)
	require.Error(t, err)
}

func TestBuildTLSConfig_RequiresPersistedCA(t *testing.T) {
	dir := t.TempDir()

	// No ca.crt: must fail closed rather than fall back to skipping verification.
	cfg, err := buildTLSConfig("gateway.example.com:9191", dir, nil)
	require.Error(t, err)
	assert.Nil(t, cfg)

	// Garbage ca.crt: must fail.
	require.NoError(t, os.WriteFile(filepath.Join(dir, caCertFile), []byte("junk"), 0o600))
	_, err = buildTLSConfig("gateway.example.com:9191", dir, nil)
	require.Error(t, err)
}

func TestBuildTLSConfig_VerifiesAgainstPersistedCA(t *testing.T) {
	serverCert, certPEM, _ := testServerCert(t)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, caCertFile), certPEM, 0o600))

	cfg, err := buildTLSConfig("localhost:9191", dir, nil)
	require.NoError(t, err)
	assert.False(t, cfg.InsecureSkipVerify)
	assert.Equal(t, "localhost", cfg.ServerName)

	t.Run("server signed by persisted CA is accepted", func(t *testing.T) {
		require.NoError(t, handshake(t, serverCert, cfg))
	})

	t.Run("server not signed by persisted CA is rejected", func(t *testing.T) {
		attackerCert, _, _ := testServerCert(t)
		require.Error(t, handshake(t, attackerCert, cfg))
	})
}

func TestBuildRegisterTLSConfig(t *testing.T) {
	_, certPEM, fingerprint := testServerCert(t)

	t.Run("no fingerprint and no CA is refused", func(t *testing.T) {
		_, err := buildRegisterTLSConfig(workertypes.GrpcStreamOptions{
			WorkerConnectionOptions: workertypes.WorkerConnectionOptions{GatewayAddr: "gateway.example.com:9191"},
		}, t.TempDir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "fingerprint is required")
	})

	t.Run("fingerprint selects pinned verification", func(t *testing.T) {
		cfg, err := buildRegisterTLSConfig(workertypes.GrpcStreamOptions{
			WorkerConnectionOptions: workertypes.WorkerConnectionOptions{
				GatewayAddr:        "gateway.example.com:9191",
				GatewayFingerprint: fingerprint,
			},
		}, t.TempDir())
		require.NoError(t, err)
		assert.NotNil(t, cfg.VerifyPeerCertificate)
	})

	t.Run("persisted CA is used when no fingerprint is given", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, caCertFile), certPEM, 0o600))

		cfg, err := buildRegisterTLSConfig(workertypes.GrpcStreamOptions{
			WorkerConnectionOptions: workertypes.WorkerConnectionOptions{GatewayAddr: "gateway.example.com:9191"},
		}, dir)
		require.NoError(t, err)
		assert.False(t, cfg.InsecureSkipVerify)
		assert.NotNil(t, cfg.RootCAs)
	})

	t.Run("invalid fingerprint is refused", func(t *testing.T) {
		_, err := buildRegisterTLSConfig(workertypes.GrpcStreamOptions{
			WorkerConnectionOptions: workertypes.WorkerConnectionOptions{
				GatewayAddr:        "gateway.example.com:9191",
				GatewayFingerprint: "zzzz",
			},
		}, t.TempDir())
		require.Error(t, err)
	})
}

func TestHasValidTLSCredentials_EmptyDir(t *testing.T) {
	assert.False(t, hasValidTLSCredentials(context.Background(), t.TempDir()))
}
