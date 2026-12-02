package litellm

import (
	"context"
	"fmt"
	"maps"

	catalogclient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

// Keys of litellm_params that the platform owns; a provider param can never override them.
const (
	litellmParamModel         = "model"
	litellmParamTags          = "tags"
	litellmParamUseInPassThru = "use_in_pass_through"
)

func modelRequest(r Route) catalogclient.LiteLLMModelNewRequest {
	params := make(map[string]any, len(r.Params))
	maps.Copy(params, r.Params)

	if r.APIBase != "" {
		params[constants.ParamAPIBase] = r.APIBase
	}

	params[litellmParamModel] = r.UpstreamModel
	params[litellmParamTags] = []string{r.Tag}
	params[litellmParamUseInPassThru] = true

	req := catalogclient.LiteLLMModelNewRequest{
		ModelName:     r.Model,
		LiteLLMParams: params,
	}

	if r.Mode != "" {
		req.ModelInfo = &catalogclient.LiteLLMModelInfo{Mode: r.Mode}
	}

	return req
}

func passThroughID(r Route) string {
	return fmt.Sprintf("%s-token-passthrough-%s", r.Provider, r.Tag)
}

func passThroughRequest(r Route) catalogclient.LiteLLMPassThroughRequest {
	return catalogclient.LiteLLMPassThroughRequest{
		ID:             passThroughID(r),
		Path:           fmt.Sprintf("/tokenize/%s", r.Tag),
		Target:         r.TokenizeURL,
		Methods:        []string{"POST"},
		Auth:           false,
		ForwardHeaders: true,
	}
}

// ProbeError reports that a route was registered but the gateway could not reach the model.
type ProbeError struct {
	reason string
	detail string // the endpoint's own error, when LiteLLM reported one
}

func (e *ProbeError) Error() string {
	return "LiteLLM connectivity probe failed: " + e.reason
}

// Detail returns the most specific failure text the probe has: the endpoint's own error when
// LiteLLM reported one, else the reason.
func (e *ProbeError) Detail() string {
	if e.detail != "" {
		return e.detail
	}

	return e.reason
}

// Gateway wraps the LiteLLM client with the registration workflow shared by all model deployment types.
type Gateway struct {
	client catalogclient.LiteLLMClient
}

// NewGateway creates a Gateway that registers routes through client.
func NewGateway(client catalogclient.LiteLLMClient) Gateway {
	return Gateway{client: client}
}

// Register adds the route to LiteLLM and verifies it with a health probe. If the probe fails the
// route is removed again and a *ProbeError is returned. A failure to register the tokenize
// passthrough is also an error and triggers the same rollback.
func (g Gateway) Register(ctx context.Context, r *Route) error {
	modelID, err := g.client.RegisterModel(ctx, modelRequest(*r))
	if err != nil {
		return fmt.Errorf("failed to register model in litellm: %w", err)
	}
	r.LiteLLMModelID = modelID

	if err := g.Probe(ctx, r.LiteLLMModelID); err != nil {
		g.Deregister(ctx, *r)

		return err
	}

	if r.TokenizeURL != "" {
		if err := g.client.RegisterPassThrough(ctx, passThroughRequest(*r)); err != nil {
			g.Deregister(ctx, *r)

			return fmt.Errorf("failed to register tokenize passthrough for %s: %w", r.Tag, err)
		}
	}

	return nil
}

// Deregister removes the route (best effort). It runs on a context detached from cancellation so
// rollback still happens when the originating request has been cancelled.
func (g Gateway) Deregister(ctx context.Context, r Route) {
	ctx = context.WithoutCancel(ctx)

	if r.LiteLLMModelID != "" {
		if err := g.client.DeregisterModel(ctx, r.LiteLLMModelID); err != nil {
			logger.WarningfCtx(ctx, "failed to deregister litellm model %q: %v", r.LiteLLMModelID, err)
		}
	}

	if r.TokenizeURL != "" {
		if err := g.client.DeregisterPassThrough(ctx, passThroughID(r)); err != nil {
			logger.WarningfCtx(ctx, "failed to deregister tokenize passthrough %q: %v", passThroughID(r), err)
		}
	}
}

// Remove deletes everything the gateway holds for a model that is being deleted, in this order:
// its public key, its tokenize passthrough, then the LiteLLM model, so nothing can reach the model
// through a leftover key or passthrough once the model is gone. Unlike Deregister, a failure is
// returned so that the model is not forgotten while part of it remains, and a retry starts over.
// Removing something that is already gone is not an error.
//
// The key and the passthrough are always removed: whether they were created is not recorded, and
// a missing one is not an error. The model is skipped when the route has no LiteLLMModelID, which
// is the case for a model whose registration never completed.
func (g Gateway) Remove(ctx context.Context, r Route) error {
	if err := g.client.DeleteKeysByAlias(ctx, []string{r.KeyAlias}); err != nil {
		return fmt.Errorf("failed to revoke litellm key %q: %w", r.KeyAlias, err)
	}

	if err := g.client.DeregisterPassThrough(ctx, passThroughID(r)); err != nil {
		return fmt.Errorf("failed to deregister tokenize passthrough %q: %w", passThroughID(r), err)
	}

	if r.LiteLLMModelID != "" {
		if err := g.client.DeregisterModel(ctx, r.LiteLLMModelID); err != nil {
			return fmt.Errorf("failed to deregister litellm model %q: %w", r.LiteLLMModelID, err)
		}
	}

	return nil
}

// Probe checks that LiteLLM reports at least one healthy endpoint for the model. Otherwise it
// returns a *ProbeError.
func (g Gateway) Probe(ctx context.Context, litellmModelID string) error {
	resp, err := g.client.HealthProbe(ctx, litellmModelID)
	if err != nil {
		return &ProbeError{reason: err.Error()}
	}

	if resp != nil && resp.HealthyCount > 0 {
		return nil
	}

	probeErr := &ProbeError{reason: "endpoint is unhealthy"}
	if resp != nil && len(resp.UnhealthyEndpoints) > 0 {
		probeErr.detail = resp.UnhealthyEndpoints[0].Error
	}

	return probeErr
}

// GetModelInfo returns the model information from LiteLLM.
func (g Gateway) GetModelInfo(ctx context.Context, litellmModelID string) (*catalogclient.LiteLLMModelInfoResponse, error) {
	return g.client.GetModelInfo(ctx, litellmModelID)
}
