package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/registry"
)

func fastCheck(t *testing.T, budget time.Duration) {
	t.Helper()

	origBudget, origInterval := workerCheckBudget, workerCheckInterval
	workerCheckBudget, workerCheckInterval = budget, time.Millisecond

	t.Cleanup(func() { workerCheckBudget, workerCheckInterval = origBudget, origInterval })
}

// workerIngress starts a TLS server standing in for a worker's private ingress. It serves a
// certificate for host, signed by the gateway CA, and requires a client certificate from that CA.
// It returns the gateway the control plane checks it from, and the server's port.
func workerIngress(t *testing.T, host string, handler http.HandlerFunc) (*Gateway, string) {
	t.Helper()

	caKey, caCert, caDER, err := generateCA()
	require.NoError(t, err)

	pool := x509.NewCertPool()
	pool.AddCert(caCert)

	srvKey, srvDER, err := generateServerCert(caCert, caKey, []string{host})
	require.NoError(t, err)

	_ = caDER

	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{srvDER}, PrivateKey: srvKey}},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)

	// The control plane presents the same certificate it serves, as the real gateway does.
	return &Gateway{
		serverCert: tls.Certificate{Certificate: [][]byte{srvDER}, PrivateKey: srvKey},
		caCertPool: pool,
	}, port
}

func TestProbeWorkerIngress(t *testing.T) {
	const host = "w1.example.com"

	t.Run("passes when the health endpoint answers 200", func(t *testing.T) {
		fastCheck(t, time.Second)

		g, port := workerIngress(t, host, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/internal/health", r.URL.Path)
			// Caddy's strict SNI check compares the host name in Host (the port is ignored) with
			// the TLS server name.
			hostname, _, err := net.SplitHostPort(r.Host)
			assert.NoError(t, err)
			assert.Equal(t, host, hostname)
			w.WriteHeader(http.StatusOK)
		})

		// The host name does not resolve here: the request must dial the IP.
		assert.NoError(t, g.probeWorkerIngress(t.Context(), host, "127.0.0.1", port))
	})

	t.Run("fails at once when the worker answers with an error status", func(t *testing.T) {
		fastCheck(t, time.Minute)

		g, port := workerIngress(t, host, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusMisdirectedRequest)
		})

		start := time.Now()
		err := g.probeWorkerIngress(t.Context(), host, "127.0.0.1", port)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 421")
		assert.Less(t, time.Since(start), 5*time.Second, "a refused request is not retried")
	})

	t.Run("fails when the certificate is not valid for the host", func(t *testing.T) {
		fastCheck(t, time.Minute)

		g, port := workerIngress(t, "other.example.com", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})

		assert.Error(t, g.probeWorkerIngress(t.Context(), host, "127.0.0.1", port))
	})

	t.Run("gives up after the budget when nothing listens", func(t *testing.T) {
		fastCheck(t, 100*time.Millisecond)

		g, port := workerIngress(t, host, func(http.ResponseWriter, *http.Request) {})

		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		_, unused, _ := net.SplitHostPort(l.Addr().String())
		require.NoError(t, l.Close())

		_ = port

		assert.Error(t, g.probeWorkerIngress(t.Context(), host, "127.0.0.1", unused))
	})
}

func TestVerifyWorkerIngress(t *testing.T) {
	const host = "pw.10.0.0.5.nip.io"

	register := func(t *testing.T, meta map[string]string) *Gateway {
		t.Helper()

		reg := registry.New(newFakeWorkerRepo())
		_, err := reg.Register(t.Context(), "pw", "podman", meta)
		require.NoError(t, err)

		return &Gateway{registry: reg, runtimeType: types.RuntimeTypePodman}
	}

	t.Run("a failure with --address is an error that says how to fix it", func(t *testing.T) {
		fastCheck(t, 50*time.Millisecond)

		g := register(t, map[string]string{
			workerconstants.MetaKeyDomainSuffix: "10.0.0.5.nip.io",
			workerconstants.MetaKeyAddress:      "127.0.0.1",
			// Nothing listens on this port.
			workerconstants.MetaKeyPrivateIngressPort: "1",
		})

		err := g.verifyWorkerIngress(t.Context(), "pw")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot reach worker pw at 127.0.0.1")
		assert.Contains(t, err.Error(), host)
		assert.Contains(t, err.Error(), "--address")
	})

	t.Run("a failure without --address is only logged", func(t *testing.T) {
		fastCheck(t, 50*time.Millisecond)

		g := register(t, map[string]string{
			workerconstants.MetaKeyDomainSuffix:       "invalid",
			workerconstants.MetaKeyPrivateIngressPort: "1",
		})

		assert.NoError(t, g.verifyWorkerIngress(t.Context(), "pw"))
	})

	t.Run("the co-located local worker is not checked", func(t *testing.T) {
		g := &Gateway{registry: registry.New(nil), runtimeType: types.RuntimeTypePodman}

		assert.NoError(t, g.verifyWorkerIngress(t.Context(), workerconstants.LocalWorkerName))
	})
}

func TestVerifyAndRegisterEgress(t *testing.T) {
	setup := func(t *testing.T, meta map[string]string) (*Gateway, *recordingProxy) {
		t.Helper()

		rp := &recordingProxy{}
		origProxy, origAddr := proxyFor, liteLLMIngressAddr
		proxyFor = func(*Gateway, string) proxy.ProxyManager { return rp }
		liteLLMIngressAddr = func(context.Context, types.RuntimeType) (string, string, error) {
			return "cp.example.com", "443", nil
		}
		t.Cleanup(func() { proxyFor, liteLLMIngressAddr = origProxy, origAddr })

		reg := registry.New(newFakeWorkerRepo())
		_, err := reg.Register(t.Context(), "pw", "podman", meta)
		require.NoError(t, err)

		return &Gateway{registry: reg, runtimeType: types.RuntimeTypePodman}, rp
	}

	t.Run("a failed check ends the stream with FailedPrecondition and registers no route", func(t *testing.T) {
		fastCheck(t, 50*time.Millisecond)

		g, rp := setup(t, map[string]string{
			workerconstants.MetaKeyDomainSuffix:       "10.0.0.5.nip.io",
			workerconstants.MetaKeyAddress:            "127.0.0.1",
			workerconstants.MetaKeyPrivateIngressPort: "1",
		})

		errCh := make(chan error, 1)
		g.verifyAndRegisterEgress(t.Context(), "pw", errCh)

		require.Len(t, errCh, 1)
		assert.Equal(t, codes.FailedPrecondition, status.Code(<-errCh))
		assert.Empty(t, rp.egress, "the worker gets no LiteLLM route when it cannot be reached")
	})

	t.Run("a passing check registers the LiteLLM route", func(t *testing.T) {
		fastCheck(t, time.Second)

		g, rp := setup(t, map[string]string{workerconstants.MetaKeyDomainSuffix: "10.0.0.5.nip.io"})

		// Without --address the check only logs, so the route is registered.
		errCh := make(chan error, 1)
		g.verifyAndRegisterEgress(t.Context(), "pw", errCh)

		assert.Empty(t, errCh)
		assert.Len(t, rp.egress, 1)
	})
}
