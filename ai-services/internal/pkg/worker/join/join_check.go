package join

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/mock"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	workercaddy "github.com/project-ai-services/ai-services/internal/pkg/worker/caddy"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/payload"
)

// liteLLMHealthPath is a LiteLLM health endpoint, reached through the worker's egress route.
const liteLLMHealthPath = workerconstants.LiteLLMPathPrefix + "/health/liveliness"

// The worker waits up to joinVerifyTimeout for the control plane to give it the LiteLLM route and
// for LiteLLM to answer through it. They are variables so tests can shorten them.
var (
	joinVerifyTimeout        = 150 * time.Second
	joinVerifyInterval       = 3 * time.Second
	joinVerifyRequestTimeout = 10 * time.Second
)

// errJoinCheck marks an error from the worker's own join check, which retrying the stream cannot fix.
var errJoinCheck = errors.New("worker join check failed")

// verifyControlPlane checks that this worker reaches LiteLLM on the control plane through its own
// Caddy: a real request over the egress route, so a name, address, certificate or Host problem
// shows up now and not on the first model call. A 200 also shows the control plane reached this
// worker's ingress, since the control plane registers the route only after that check passes.
//
// It does nothing for a worker without a Caddy, and it logs WorkerJoinSuccess once the check passes.
func verifyControlPlane(ctx context.Context, pr *workercaddy.ProxyRouter) error {
	egressURL, ok := egressHealthURL()
	if pr == nil || mock.Enabled() || !ok {
		logger.InfolnCtx(ctx, workerconstants.WorkerJoinSuccess)

		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, joinVerifyTimeout)
	defer cancel()

	if err := waitForEgressRoute(ctx, pr); err != nil {
		return fmt.Errorf("%w: %w", errJoinCheck, err)
	}

	if err := waitForLiteLLM(ctx, egressURL); err != nil {
		return fmt.Errorf("%w: the worker cannot reach LiteLLM on the control plane through %s: %w; "+
			"if the control plane host name does not resolve from this worker, re-join with "+
			"--add-host <control-plane host>:<control-plane IP> and --address <this worker's IP>",
			errJoinCheck, egressURL, err)
	}

	logger.InfolnCtx(ctx, workerconstants.WorkerJoinSuccess)

	return nil
}

// egressHealthURL builds the URL of the LiteLLM health endpoint on this worker's Caddy egress
// server. The Caddy host is the one in CADDY_ADMIN_URL, which the worker is deployed with.
func egressHealthURL() (string, bool) {
	raw := utils.GetEnv(proxy.CaddyAdminURLEnvVar, "")
	if raw == "" {
		return "", false
	}

	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", false
	}

	return "http://" + u.Hostname() + ":" + proxy.PrivateEgressPort + liteLLMHealthPath, true
}

// waitForEgressRoute waits until the control plane has registered the LiteLLM egress route. Caddy
// answers an empty 200 on a path with no route, so a 200 means nothing before the route exists.
func waitForEgressRoute(ctx context.Context, pr *workercaddy.ProxyRouter) error {
	var lastErr error

	for {
		_, lastErr = pr.ManageProxyRoute(ctx, payload.ProxyRouteOpGet, payload.Route{ID: workerconstants.LiteLLMEgressRouteID})
		if lastErr == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("the control plane did not register the LiteLLM route on this worker: %w", lastErr)
		case <-time.After(joinVerifyInterval):
		}
	}
}

// waitForLiteLLM requests the health URL until it answers 200 or ctx ends, and returns the last
// failure.
func waitForLiteLLM(ctx context.Context, healthURL string) error {
	client := &http.Client{Timeout: joinVerifyRequestTimeout}

	var lastErr error

	for {
		if lastErr = getOK(ctx, client, healthURL); lastErr == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(joinVerifyInterval):
		}
	}
}

func getOK(ctx context.Context, client *http.Client, healthURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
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
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	return nil
}
