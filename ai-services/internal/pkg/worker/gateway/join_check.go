package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// workerHealthPath is the health endpoint of a worker's private mTLS ingress.
	workerHealthPath = "/internal/health"

	// workerRequestTimeout bounds one health request to a worker.
	workerRequestTimeout = 10 * time.Second
)

// workerCheckBudget and workerCheckInterval bound how long the control plane waits for a worker's
// private ingress to answer: its Caddy only serves once the worker holds a certificate. The budget
// stays below the time `worker join` watches the worker's log for a failure. They are variables so
// tests can shorten them.
var (
	workerCheckBudget   = 90 * time.Second
	workerCheckInterval = 5 * time.Second
)

// healthStatusError is returned when the worker's ingress answered with a status other than 200.
type healthStatusError struct{ code int }

func (e *healthStatusError) Error() string {
	return fmt.Sprintf("the health endpoint answered HTTP %d", e.code)
}

// verifyAndRegisterEgress checks that the control plane can reach the worker's private ingress,
// then gives the worker a route to LiteLLM on the control plane. A failed check ends the stream
// with FailedPrecondition, so the worker stops retrying and `worker join` reports the error.
func (g *Gateway) verifyAndRegisterEgress(ctx context.Context, workerName string, errCh chan<- error) {
	if err := g.verifyWorkerIngress(ctx, workerName); err != nil {
		if ctx.Err() == nil {
			logger.ErrorfCtx(ctx, "WorkerGateway: worker %s failed its join check: %v", workerName, err)

			select {
			case errCh <- status.Errorf(codes.FailedPrecondition, "%v", err):
			case <-ctx.Done():
			}
		}

		return
	}

	g.registerLiteLLMEgress(ctx, workerName, errCh)
}

// verifyWorkerIngress sends GET /internal/health to the worker's private ingress the way the
// control-plane Caddy will: over mTLS with the gateway certificate, verifying the worker's host
// name. A real request, and not only a TLS handshake, also catches a Host and SNI mismatch.
//
// When the worker was joined with --address the request dials that IP and a failure ends the join.
// Without it the backend's own name resolution can differ from the Caddy's, so a failure is only
// logged.
func (g *Gateway) verifyWorkerIngress(ctx context.Context, workerName string) error {
	if !g.liteLLMEgressEnabled(workerName) {
		return nil
	}

	meta, _ := g.registry.WorkerMetadata(workerName)

	host := registry.IngressHost(workerName, meta)
	address := meta[workerconstants.MetaKeyAddress]

	port := meta[workerconstants.MetaKeyPrivateIngressPort]
	if port == "" {
		port = proxy.DefaultPrivateIngressPort
	}

	dial := host
	if address != "" {
		dial = address
	}

	err := g.probeWorkerIngress(ctx, host, dial, port)
	if err == nil {
		return nil
	}

	if address == "" {
		logger.WarningfCtx(ctx, "WorkerGateway: the control plane could not reach worker %s at %s: %v; "+
			"if the worker's host name does not resolve from the control plane, re-join it with --address <worker IP>",
			workerName, dial, err)

		return nil
	}

	return fmt.Errorf("the control plane cannot reach worker %s at %s (certificate host %s): %w; "+
		"re-join the worker with --address set to an IP the control plane can reach", workerName, dial, host, err)
}

// probeWorkerIngress requests the health endpoint until it answers 200 or workerCheckBudget runs
// out. A failure that retrying cannot fix is returned at once.
func (g *Gateway) probeWorkerIngress(ctx context.Context, host, dial, port string) error {
	ctx, cancel := context.WithTimeout(ctx, workerCheckBudget)
	defer cancel()

	client := &http.Client{
		Timeout: workerRequestTimeout,
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{Certificates: []tls.Certificate{g.serverCert}, RootCAs: g.caCertPool, ServerName: host},
			DisableKeepAlives: true,
			// Dial the IP while the URL, the Host header and the certificate check keep the host name.
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: workerRequestTimeout}).DialContext(ctx, network, net.JoinHostPort(dial, port))
			},
		},
	}
	defer client.CloseIdleConnections()

	url := "https://" + net.JoinHostPort(host, port) + workerHealthPath

	for {
		err := getHealth(ctx, client, url)
		if err == nil || isPermanent(err) {
			return err
		}

		select {
		case <-ctx.Done():
			return err
		case <-time.After(workerCheckInterval):
		}
	}
}

func getHealth(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}

	defer func() { _ = resp.Body.Close() }()

	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return &healthStatusError{code: resp.StatusCode}
	}

	return nil
}

// isPermanent reports whether err is a configuration problem that retrying cannot fix: the name
// does not resolve, the worker's certificate is not valid for the name, or the worker's ingress
// answered but refused the request. A refused connection or a timeout may only mean the worker's
// Caddy is not up yet.
func isPermanent(err error) bool {
	var (
		dnsErr    *net.DNSError
		verifyErr *tls.CertificateVerificationError
		statusErr *healthStatusError
		certErr   x509.UnknownAuthorityError
	)

	return errors.As(err, &dnsErr) || errors.As(err, &verifyErr) || errors.As(err, &statusErr) || errors.As(err, &certErr)
}
