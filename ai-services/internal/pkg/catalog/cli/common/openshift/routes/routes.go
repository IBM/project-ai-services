// Package routes manages control-plane proxy routes for private mTLS communication with workers on OpenShift.
package routes

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

const (
	ingressAttempts      = 30
	ingressRetryInterval = 10 * time.Second

	// catalogAPIPort is the port of the catalog-api Service.
	catalogAPIPort = "8080"
)

// RegisterIngress exposes LiteLLM and the catalog's service-auth endpoints on the control-plane
// Caddy's private mTLS ingress, so services on a remote worker can reach them, as `configure` does
// on Podman. The Caddy Admin API is only reachable from the backend pod on OpenShift, so the
// backend registers the routes. Registering an existing route is a no-op, so it is safe on every
// start. Each route retries until Caddy answers or ctx ends, because Caddy only starts once the
// gateway PKI exists. Every route is attempted and every failure is reported.
func RegisterIngress(ctx context.Context) error {
	return errors.Join(
		RegisterLiteLLMIngress(ctx),
		RegisterCatalogAuthIngress(ctx),
	)
}

// RegisterLiteLLMIngress exposes LiteLLM on the control-plane Caddy's private mTLS ingress.
func RegisterLiteLLMIngress(ctx context.Context) error {
	upstream, err := liteLLMUpstream()
	if err != nil {
		return err
	}

	return registerIngress(ctx, "LiteLLM", proxy.IngressRoute{
		ID:         workerconstants.LiteLLMIngressRouteID,
		PathPrefix: workerconstants.LiteLLMPathPrefix,
		Upstream:   upstream,
		Terminal:   true,
	})
}

// RegisterCatalogAuthIngress exposes the catalog's service-auth endpoints (JWKS, code exchange and
// service-credential token) on the control-plane Caddy's private mTLS ingress, so services on a
// remote worker reach the catalog without its public Route or a CA bundle. Only the exact
// (method, path) pairs in proxy.CatalogAuthRules are routed.
func RegisterCatalogAuthIngress(ctx context.Context) error {
	return registerIngress(ctx, "catalog-auth", proxy.IngressRoute{
		ID:           workerconstants.CatalogAuthIngressRouteID,
		PathPrefix:   workerconstants.CatalogAuthPathPrefix,
		Upstream:     catalogutils.OpenShiftCatalogServiceEndpoint() + ":" + catalogAPIPort,
		Terminal:     true,
		AllowedRules: proxy.CatalogAuthRules,
	})
}

// registerIngress registers route on the control-plane Caddy, retrying until Caddy answers or ctx ends.
func registerIngress(ctx context.Context, label string, route proxy.IngressRoute) error {
	pm, err := proxy.GetCaddyProxyManager()
	if err != nil {
		return err
	}

	for attempt := 1; attempt <= ingressAttempts; attempt++ {
		if err = pm.RegisterIngressRoute(ctx, route); err == nil {
			return nil
		}

		logger.WarningfCtx(ctx, "%s ingress route (attempt %d/%d): %v", label, attempt, ingressAttempts, err)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(ingressRetryInterval):
		}
	}

	return fmt.Errorf("gave up registering the %s ingress route after %d attempts: %w", label, ingressAttempts, err)
}

// liteLLMUpstream returns the "host:port" of LiteLLM, taken from the endpoint the backend uses.
func liteLLMUpstream() (string, error) {
	raw := utils.GetEnv(catalogconstants.LiteLLMEndpointEnvVar, "")
	if raw == "" {
		return "", fmt.Errorf("%s environment variable not set", catalogconstants.LiteLLMEndpointEnvVar)
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("cannot derive the LiteLLM upstream from %s=%q", catalogconstants.LiteLLMEndpointEnvVar, raw)
	}

	return u.Host, nil
}
