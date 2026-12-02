// Package routes manages worker-side proxy routes for private mTLS communication with the control plane.
package routes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

const (
	// egressAttempts and egressRetryInterval bound how long the gateway waits for a
	// joining worker's Caddy, which only starts once the worker has registered.
	egressAttempts      = 30
	egressRetryInterval = 10 * time.Second
)

// controlPlaneEgressRoute builds a worker-side route that forwards plain HTTP under pathPrefix
// over mTLS to the control-plane private ingress, dialed at host:port. host is also the name
// verified against the gateway server certificate, so it has to be one of that certificate's SANs
// and one the worker's Caddy can resolve.
func controlPlaneEgressRoute(id, pathPrefix, host, port string) proxy.EgressRoute {
	return proxy.EgressRoute{
		ID:                     id,
		PathPrefix:             pathPrefix,
		DialUpstream:           host + ":" + port,
		ClientCertPath:         workerconstants.WorkerTLSDir + "/tls.crt",
		EncryptedClientKeyPath: workerconstants.WorkerTLSDir + "/tls.key",
		SecretFilePath:         workerconstants.WorkerMTLSKeyPath,
		TrustedCACertPath:      workerconstants.WorkerTLSDir + "/ca.crt",
		ServerName:             host,
	}
}

// LiteLLMEgressRoute builds the worker-side route that forwards LiteLLM calls over mTLS to the
// control-plane private ingress, dialed at host:port.
func LiteLLMEgressRoute(host, port string) proxy.EgressRoute {
	return controlPlaneEgressRoute(workerconstants.LiteLLMEgressRouteID, workerconstants.LiteLLMPathPrefix, host, port)
}

// CatalogAuthEgressRoute builds the worker-side route that forwards catalog service-auth calls
// (JWKS, code exchange, service-credential token) over mTLS to the control-plane private ingress,
// dialed at host:port.
func CatalogAuthEgressRoute(host, port string) proxy.EgressRoute {
	return controlPlaneEgressRoute(workerconstants.CatalogAuthEgressRouteID, workerconstants.CatalogAuthPathPrefix, host, port)
}

// RegisterLiteLLMEgress registers the LiteLLM egress route on the worker's Caddy so services on
// the worker can reach LiteLLM through the control plane, which is dialed at host:port. Registering
// an existing route is a no-op, so it is safe on every (re)connect. It retries until the worker's
// Caddy answers or ctx ends (the stream closed).
func RegisterLiteLLMEgress(ctx context.Context, pm proxy.ProxyManager, workerName, host, port string) error {
	return registerEgress(ctx, pm, workerName, "LiteLLM", LiteLLMEgressRoute(host, port))
}

// RegisterCatalogAuthEgress registers the catalog-auth egress route on the worker's Caddy so
// services on the worker reach the catalog's service-auth endpoints through the control plane.
// It has the same idempotence and retry behaviour as RegisterLiteLLMEgress.
func RegisterCatalogAuthEgress(ctx context.Context, pm proxy.ProxyManager, workerName, host, port string) error {
	return registerEgress(ctx, pm, workerName, "catalog-auth", CatalogAuthEgressRoute(host, port))
}

// RegisterControlPlaneEgress registers every control-plane egress route on the worker's Caddy.
// Every route is attempted and every failure is reported.
func RegisterControlPlaneEgress(ctx context.Context, pm proxy.ProxyManager, workerName, host, port string) error {
	return errors.Join(
		RegisterLiteLLMEgress(ctx, pm, workerName, host, port),
		RegisterCatalogAuthEgress(ctx, pm, workerName, host, port),
	)
}

func registerEgress(ctx context.Context, pm proxy.ProxyManager, workerName, label string, route proxy.EgressRoute) error {
	var err error

	for attempt := 1; attempt <= egressAttempts; attempt++ {
		err = pm.RegisterEgressRoute(ctx, route)
		if err == nil {
			logger.InfofCtx(ctx, "WorkerGateway: registered %s egress route on worker %s", label, workerName)

			return nil
		}

		logger.WarningfCtx(ctx, "WorkerGateway: %s egress on worker %s (attempt %d/%d): %v",
			label, workerName, attempt, egressAttempts, err)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(egressRetryInterval):
		}
	}

	return fmt.Errorf("gave up registering %s egress on worker %s after %d attempts: %w", label, workerName, egressAttempts, err)
}
