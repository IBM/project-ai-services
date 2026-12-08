package join

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	workerpb "github.com/project-ai-services/ai-services/internal/pkg/worker/proto"
	workertypes "github.com/project-ai-services/ai-services/internal/pkg/worker/types"
)

const testWorkerName = "worker-under-test"

// fakeGateway is a minimal WorkerGateway that signs worker CSRs with its own CA,
// mirroring the real gateway, and records what it was sent.
type fakeGateway struct {
	workerpb.UnimplementedWorkerGatewayServer

	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
	caPEM  []byte

	// returnEmptyCA makes Register answer without a CA, as a broken/hostile gateway might.
	returnEmptyCA bool

	registerCalls atomic.Int32
	lastToken     atomic.Value // string
}

func (g *fakeGateway) Register(_ context.Context, req *workerpb.RegisterRequest) (*workerpb.RegisterResponse, error) {
	g.registerCalls.Add(1)
	g.lastToken.Store(req.GetPreSharedToken())

	block, _ := pem.Decode(req.GetCsrPem())
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, err
	}

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: testWorkerName},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, g.caCert, csr.PublicKey, g.caKey)
	if err != nil {
		return nil, err
	}

	resp := &workerpb.RegisterResponse{
		TlsCertPem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		CaCertPem:  g.caPEM,
	}
	if g.returnEmptyCA {
		resp.CaCertPem = nil
	}

	return resp, nil
}

// startFakeGateway starts a TLS gRPC gateway whose server certificate is signed by
// its own CA and valid for "localhost". It returns the gateway, its host:port and
// the SHA-256 fingerprint (hex) of the server leaf certificate.
func startFakeGateway(t *testing.T, returnEmptyCA bool) (*fakeGateway, string, string) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "gateway"},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	require.NoError(t, err)

	gw := &fakeGateway{
		caCert:        caCert,
		caKey:         caKey,
		caPEM:         pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		returnEmptyCA: returnEmptyCA,
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{srvDER}, PrivateKey: srvKey}},
	})))
	workerpb.RegisterWorkerGatewayServer(srv, gw)

	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	_, port, err := net.SplitHostPort(lis.Addr().String())
	require.NoError(t, err)

	return gw, "localhost:" + port, fingerprintOf(srvDER)
}

func fingerprintOf(der []byte) string {
	return hexSHA256(der)
}

func registerOpts(addr, token, fingerprint string) workertypes.GrpcStreamOptions {
	return workertypes.GrpcStreamOptions{
		WorkerConnectionOptions: workertypes.WorkerConnectionOptions{
			GatewayAddr:        addr,
			Token:              token,
			GatewayFingerprint: fingerprint,
		},
	}
}

func TestRegister_PinnedGateway_PersistsCredentials(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	gw, addr, fingerprint := startFakeGateway(t, false)
	dir := t.TempDir()

	name, err := registerInto(context.Background(), registerOpts(addr, "tok-123", fingerprint), types.RuntimeTypePodman, "", dir)
	require.NoError(t, err)

	assert.Equal(t, testWorkerName, name)
	assert.Equal(t, int32(1), gw.registerCalls.Load())
	assert.Equal(t, "tok-123", gw.lastToken.Load())

	for _, f := range []string{tlsCertFile, tlsKeyFile, caCertFile} {
		assert.FileExists(t, filepath.Join(dir, f))
	}

	// The persisted material must now count as valid enrolled credentials, and the
	// stored CA must authenticate the gateway for the follow-up mTLS dial.
	assert.True(t, hasValidTLSCredentials(context.Background(), dir))

	cert, err := loadClientCert(dir)
	require.NoError(t, err)
	cfg, err := buildTLSConfig(addr, dir, &cert)
	require.NoError(t, err)
	assert.False(t, cfg.InsecureSkipVerify)
}

// The core regression test for the reported issue: an impersonating gateway must
// never see the token, must never be asked to sign a CSR, and must leave no trust
// material behind.
func TestRegister_WrongGateway_NeverReceivesToken(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	attacker, attackerAddr, _ := startFakeGateway(t, false)
	_, _, realFingerprint := startFakeGateway(t, false) // the genuine gateway's pin
	dir := t.TempDir()

	_, err := registerInto(context.Background(), registerOpts(attackerAddr, "secret-token", realFingerprint), types.RuntimeTypePodman, "", dir)
	require.Error(t, err)

	assert.Zero(t, attacker.registerCalls.Load(), "Register must not reach a gateway that fails the pin")
	assert.Nil(t, attacker.lastToken.Load(), "the token must not be disclosed to a gateway that fails the pin")

	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	assert.Empty(t, entries, "no trust material may be persisted from an unauthenticated gateway")
}

func TestRegister_NoFingerprintNoCA_FailsBeforeDialing(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	gw, addr, _ := startFakeGateway(t, false)
	dir := t.TempDir()

	_, err := registerInto(context.Background(), registerOpts(addr, "secret-token", ""), types.RuntimeTypePodman, "", dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fingerprint is required")

	assert.Zero(t, gw.registerCalls.Load())
	entries, _ := os.ReadDir(dir)
	assert.Empty(t, entries)
}

func TestRegister_MalformedFingerprint_FailsBeforeDialing(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	gw, addr, _ := startFakeGateway(t, false)

	_, err := registerInto(context.Background(), registerOpts(addr, "secret-token", "not-hex"), types.RuntimeTypePodman, "", t.TempDir())
	require.Error(t, err)
	assert.Zero(t, gw.registerCalls.Load())
}

// A non-writable TLS directory (e.g. a root-owned worker-tls volume) must fail
// before Register so the single-use bootstrap token is not consumed.
func TestRegister_NonWritableTLSDir_DoesNotConsumeToken(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks")
	}
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	gw, addr, fingerprint := startFakeGateway(t, false)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	_, err := registerInto(context.Background(), registerOpts(addr, "secret-token", fingerprint), types.RuntimeTypePodman, "", dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not writable")
	assert.Zero(t, gw.registerCalls.Load(), "Register must not be called when the TLS dir is not writable")
}

// A gateway that passes the pin but returns no CA must not leave a half-enrolled
// worker (a client cert with nothing to authenticate the gateway against).
func TestRegister_EmptyCAInResponse_IsRejected(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	_, addr, fingerprint := startFakeGateway(t, true)
	dir := t.TempDir()

	_, err := registerInto(context.Background(), registerOpts(addr, "tok", fingerprint), types.RuntimeTypePodman, "", dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty certificate or CA")

	entries, _ := os.ReadDir(dir)
	assert.Empty(t, entries)
}

// Re-registration (e.g. expired client cert) with a CA already on disk and no
// fingerprint authenticates the gateway through the stored CA.
func TestRegister_ReRegistrationUsesPersistedCA(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	gw, addr, fingerprint := startFakeGateway(t, false)
	dir := t.TempDir()

	_, err := registerInto(context.Background(), registerOpts(addr, "tok-1", fingerprint), types.RuntimeTypePodman, "", dir)
	require.NoError(t, err)

	_, err = registerInto(context.Background(), registerOpts(addr, "tok-2", ""), types.RuntimeTypePodman, "", dir)
	require.NoError(t, err)
	assert.Equal(t, int32(2), gw.registerCalls.Load())
	assert.Equal(t, "tok-2", gw.lastToken.Load())
}

// A stored CA for a different gateway must not let an impostor through on re-registration.
func TestRegister_ReRegistration_RejectsGatewayNotSignedByPersistedCA(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	_, genuineAddr, genuineFingerprint := startFakeGateway(t, false)
	dir := t.TempDir()

	_, err := registerInto(context.Background(), registerOpts(genuineAddr, "tok-1", genuineFingerprint), types.RuntimeTypePodman, "", dir)
	require.NoError(t, err)

	attacker, attackerAddr, _ := startFakeGateway(t, false)

	_, err = registerInto(context.Background(), registerOpts(attackerAddr, "tok-2", ""), types.RuntimeTypePodman, "", dir)
	require.Error(t, err)
	assert.Zero(t, attacker.registerCalls.Load())
	assert.Nil(t, attacker.lastToken.Load())
}

// A worker whose ca.crt is gone is not "enrolled": it must re-register rather than
// reconnect with a client cert and nothing to authenticate the gateway.
func TestHasValidTLSCredentials_MissingCAIsNotEnrolled(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	_, addr, fingerprint := startFakeGateway(t, false)
	dir := t.TempDir()

	_, err := registerInto(context.Background(), registerOpts(addr, "tok", fingerprint), types.RuntimeTypePodman, "", dir)
	require.NoError(t, err)
	require.True(t, hasValidTLSCredentials(context.Background(), dir))

	require.NoError(t, os.Remove(filepath.Join(dir, caCertFile)))
	assert.False(t, hasValidTLSCredentials(context.Background(), dir))
}

func TestHasValidTLSCredentials_CertNotSignedByStoredCA(t *testing.T) {
	t.Setenv(workerconstants.MTLSEncryptionKeyEnv, "test-encryption-key")

	_, addr, fingerprint := startFakeGateway(t, false)
	dir := t.TempDir()

	_, err := registerInto(context.Background(), registerOpts(addr, "tok", fingerprint), types.RuntimeTypePodman, "", dir)
	require.NoError(t, err)

	// Replace the stored CA with an unrelated one (what a CA swap by an attacker looks like).
	_, otherCAPEM, _ := testServerCert(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, caCertFile), otherCAPEM, 0o600))

	assert.False(t, hasValidTLSCredentials(context.Background(), dir))
}
