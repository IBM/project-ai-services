// Package routes manages control-plane proxy routes for private mTLS communication with workers on OpenShift.
package routes

import (
	"context"
	"fmt"
	"net/url"
	"time"

	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

const (
	liteLLMIngressAttempts      = 30
	liteLLMIngressRetryInterval = 10 * time.Second
)

// RegisterLiteLLMIngress exposes LiteLLM on the control-plane Caddy's private mTLS ingress, so
// services on a remote worker can reach it, as `configure` does on Podman. The Caddy Admin API is
// only reachable from the backend pod on OpenShift, so the backend registers the route. Registering
// an existing route is a no-op, so it is safe on every start. It retries until Caddy answers or ctx
// ends, because Caddy only starts once the gateway PKI exists.
func RegisterLiteLLMIngress(ctx context.Context) error {
	upstream, err := liteLLMUpstream()
	if err != nil {
		return err
	}

	pm, err := proxy.GetCaddyProxyManager()
	if err != nil {
		return err
	}

	route := proxy.IngressRoute{
		ID:         workerconstants.LiteLLMIngressRouteID,
		PathPrefix: workerconstants.LiteLLMPathPrefix,
		Upstream:   upstream,
		Terminal:   true,
	}

	for attempt := 1; attempt <= liteLLMIngressAttempts; attempt++ {
		if err = pm.RegisterIngressRoute(ctx, route); err == nil {
			return nil
		}

		logger.WarningfCtx(ctx, "LiteLLM ingress route (attempt %d/%d): %v", attempt, liteLLMIngressAttempts, err)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(liteLLMIngressRetryInterval):
		}
	}

	return fmt.Errorf("gave up registering the LiteLLM ingress route after %d attempts: %w", liteLLMIngressAttempts, err)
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
