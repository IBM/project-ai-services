package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

// API route constants for model endpoints.
const (
	modelsRoute                    = "/api/v1/models"
	getModelRoute                  = "/api/v1/models/%s"
	getModelPSRoute                = "/api/v1/models/%s/ps"
	catalogModelsRoute             = "/api/v1/catalog/models"
	catalogModelDeployOptionsRoute = "/api/v1/catalog/models/%s/deploy-options"
	generateKeyRoute               = "/api/v1/models/%s/keys"

	// maxModelsPageSize is the largest page the models API serves.
	maxModelsPageSize = 100
)

// ListModelsParams holds the optional filters for listing the caller's models. Empty fields are
// not sent. Slice fields match any of their values.
type ListModelsParams struct {
	// ComponentType filters by model role (llm, embedding, reranker).
	ComponentType string
	// DeploymentType filters by kind: "local" or "remote".
	DeploymentType string
	// ProviderIDs filters by provider (e.g. vllm-spyre, watsonx).
	ProviderIDs []string
	// Models filters by catalog model identifier.
	Models []string
	// Statuses filters by status: Running, Error, ... (local) or connected, offline (remote).
	Statuses []string
	// Search is a case-insensitive substring match on the model name.
	Search string
}

// ModelClient provides methods for interacting with the models API.
type ModelClient struct {
	client *Client
}

// NewModelClient creates a ModelClient using stored credentials.
func NewModelClient(ctx context.Context) (*ModelClient, error) {
	c, err := New(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize client: %w", err)
	}

	return &ModelClient{client: c}, nil
}

// ListModels returns every model of the caller that matches params, following the pagination of
// the API. A nil params lists all of them.
func (c *ModelClient) ListModels(ctx context.Context, params *ListModelsParams) ([]Model, error) {
	var all []Model

	for page := 1; ; page++ {
		var result modelListResponse

		resp, err := c.client.HTTPClient().R().
			SetContext(ctx).
			SetResult(&result).
			SetQueryParamsFromValues(params.query(page)).
			Get(modelsRoute)
		if err != nil {
			return nil, fmt.Errorf("list models: %w", err)
		}

		if resp.IsError() {
			return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
		}

		all = append(all, result.Data...)

		if !result.Pagination.HasNext {
			return all, nil
		}
	}
}

// CreateModel creates a new model (local pod deployment or remote connector) via POST /api/v1/models.
func (c *ModelClient) CreateModel(ctx context.Context, req *CreateModelRequest) (*CreateModelResponse, error) {
	var result CreateModelResponse

	resp, err := c.client.HTTPClient().R().
		SetContext(ctx).
		SetBody(req).
		SetResult(&result).
		Post(modelsRoute)
	if err != nil {
		return nil, fmt.Errorf("create model: %w", err)
	}

	if resp.IsError() {
		return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
	}

	return &result, nil
}

// GetModel returns the full details of the caller's model with the given ID, local or remote.
func (c *ModelClient) GetModel(ctx context.Context, id string) (*ModelDetail, error) {
	var result ModelDetail

	resp, err := c.client.HTTPClient().R().
		SetContext(ctx).
		SetResult(&result).
		Get(fmt.Sprintf(getModelRoute, url.PathEscape(id)))
	if err != nil {
		return nil, fmt.Errorf("get model: %w", err)
	}

	if resp.IsError() {
		return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
	}

	return &result, nil
}

// GetModelWithRefresh retrieves full details for a specific model by ID.
// If the server returns 401 Unauthorized, it refreshes the access token once and retries.
func (c *ModelClient) GetModelWithRefresh(ctx context.Context, id string) (*ModelDetail, error) {
	var result *ModelDetail

	err := c.client.WithTokenRefresh(ctx, func() (err error) {
		result, err = c.GetModel(ctx, id)

		return err
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

// DeleteModel deletes a model, local or remote, by ID. A local model is undeployed
// asynchronously (202) and the accepted response is returned; a remote model is deleted
// synchronously (204) and a nil response is returned.
func (c *ModelClient) DeleteModel(ctx context.Context, id string) (*DeleteModelResponse, error) {
	resp, err := c.client.HTTPClient().R().
		SetContext(ctx).
		Delete(fmt.Sprintf(getModelRoute, url.PathEscape(id)))
	if err != nil {
		return nil, fmt.Errorf("delete model: %w", err)
	}

	if resp.IsError() {
		return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
	}

	if resp.StatusCode() == http.StatusNoContent {
		return nil, nil //nolint:nilnil // a nil response signals a synchronous (remote) delete
	}

	var result DeleteModelResponse
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, fmt.Errorf("decode delete model response: %w", err)
	}

	return &result, nil
}

// GetModelPS retrieves the process and pod status of a model, local or remote, by ID.
func (c *ModelClient) GetModelPS(ctx context.Context, id string) (*ModelPS, error) {
	var result ModelPS

	resp, err := c.client.HTTPClient().R().
		SetContext(ctx).
		SetResult(&result).
		Get(fmt.Sprintf(getModelPSRoute, url.PathEscape(id)))
	if err != nil {
		return nil, fmt.Errorf("get model ps: %w", err)
	}

	if resp.IsError() {
		return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
	}

	return &result, nil
}

// GenerateModelKey generates a public virtual key for the model identified by ID. Any previous
// public key of the model is revoked by the server. The returned key is shown once and must
// never be logged.
func (c *ModelClient) GenerateModelKey(ctx context.Context, id string) (*GenerateModelKeyResponse, error) {
	var result GenerateModelKeyResponse

	resp, err := c.client.HTTPClient().R().
		SetContext(ctx).
		SetResult(&result).
		Post(fmt.Sprintf(generateKeyRoute, url.PathEscape(id)))
	if err != nil {
		return nil, fmt.Errorf("generate model key: %w", err)
	}

	if resp.IsError() {
		return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
	}

	return &result, nil
}

// ListCatalogModels returns the deployable models of the catalog, optionally only those of one
// role (llm, embedding, reranker).
func (c *ModelClient) ListCatalogModels(ctx context.Context, componentType string) ([]types.ModelCatalogEntry, error) {
	var result []types.ModelCatalogEntry

	req := c.client.HTTPClient().R().
		SetContext(ctx).
		SetResult(&result)

	if componentType != "" {
		req.SetQueryParam("component_type", componentType)
	}

	resp, err := req.Get(catalogModelsRoute)
	if err != nil {
		return nil, fmt.Errorf("list catalog models: %w", err)
	}

	if resp.IsError() {
		return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
	}

	return result, nil
}

// GetModelDeployOptions returns the providers a catalog model can be deployed with. Local providers
// carry the hardware profiles the model supports on runtimeType (e.g. "podman" or "openshift").
func (c *ModelClient) GetModelDeployOptions(ctx context.Context, modelID, runtimeType string) (*types.ModelDeployOptions, error) {
	var result types.ModelDeployOptions

	req := c.client.HTTPClient().R().
		SetContext(ctx).
		SetResult(&result)

	if runtimeType != "" {
		req.SetQueryParam("runtime", runtimeType)
	}

	resp, err := req.Get(fmt.Sprintf(catalogModelDeployOptionsRoute, url.PathEscape(modelID)))
	if err != nil {
		return nil, fmt.Errorf("get model deploy options: %w", err)
	}

	if resp.IsError() {
		return nil, &HTTPError{StatusCode: resp.StatusCode(), Message: utils.ParseErrorResponse(resp)}
	}

	return &result, nil
}

// query builds the query string of one page of the list request. It is safe on a nil receiver.
func (p *ListModelsParams) query(page int) url.Values {
	q := url.Values{}
	q.Set("page", strconv.Itoa(page))
	q.Set("page_size", strconv.Itoa(maxModelsPageSize))

	if p == nil {
		return q
	}

	if p.ComponentType != "" {
		q.Set("component_type", p.ComponentType)
	}

	if p.DeploymentType != "" {
		q.Set("deployment_type", p.DeploymentType)
	}

	if p.Search != "" {
		q.Set("q", p.Search)
	}

	for _, v := range p.ProviderIDs {
		q.Add("provider_id", v)
	}

	for _, v := range p.Models {
		q.Add("model", v)
	}

	for _, v := range p.Statuses {
		q.Add("status", v)
	}

	return q
}
