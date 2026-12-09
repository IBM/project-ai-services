package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/middleware"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/auth"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockModelService struct {
	createModelFunc func(ctx context.Context, req models.CreateModelRequest) (*models.CreateModelResponse, error)
	listModelsFunc  func(ctx context.Context, req models.ListModelsRequest) (*models.ModelListResponse, error)
	getModelFunc    func(ctx context.Context, id uuid.UUID, createdBy string) (*models.ModelDetail, error)
	deleteModelFunc func(ctx context.Context, id uuid.UUID, createdBy string) (*models.DeleteModelResponse, error)

	generateModelKeyFunc  func(ctx context.Context, id uuid.UUID, createdBy string) (*models.GenerateModelKeyResponse, error)
	getModelPSFunc        func(ctx context.Context, id uuid.UUID, createdBy string) (*models.ModelPSResponse, error)
	getModelResourcesFunc func(ctx context.Context, id uuid.UUID, createdBy string) (*types.ApplicationResourcesResponse, error)
}

func (m *mockModelService) GetModelResources(ctx context.Context, id uuid.UUID, createdBy string) (*types.ApplicationResourcesResponse, error) {
	if m.getModelResourcesFunc != nil {
		return m.getModelResourcesFunc(ctx, id, createdBy)
	}

	return &types.ApplicationResourcesResponse{Accelerators: map[string][]string{}}, nil
}

func (m *mockModelService) GetModelPS(ctx context.Context, id uuid.UUID, createdBy string) (*models.ModelPSResponse, error) {
	if m.getModelPSFunc != nil {
		return m.getModelPSFunc(ctx, id, createdBy)
	}

	return &models.ModelPSResponse{ID: id.String(), Pods: []types.Pod{}}, nil
}

func (m *mockModelService) GenerateModelKey(ctx context.Context, id uuid.UUID, createdBy string) (*models.GenerateModelKeyResponse, error) {
	if m.generateModelKeyFunc != nil {
		return m.generateModelKeyFunc(ctx, id, createdBy)
	}

	return &models.GenerateModelKeyResponse{Key: "sk-test", Type: "public", Model: "m"}, nil
}

func (m *mockModelService) DeleteModel(ctx context.Context, id uuid.UUID, createdBy string) (*models.DeleteModelResponse, error) {
	if m.deleteModelFunc != nil {
		return m.deleteModelFunc(ctx, id, createdBy)
	}

	return nil, nil
}

func (m *mockModelService) GetModelByID(ctx context.Context, id uuid.UUID, createdBy string) (*models.ModelDetail, error) {
	if m.getModelFunc != nil {
		return m.getModelFunc(ctx, id, createdBy)
	}

	return &models.ModelDetail{ModelBase: models.ModelBase{ID: id.String()}}, nil
}

func (m *mockModelService) ListModels(ctx context.Context, req models.ListModelsRequest) (*models.ModelListResponse, error) {
	if m.listModelsFunc != nil {
		return m.listModelsFunc(ctx, req)
	}

	return &models.ModelListResponse{Data: []models.ModelListItem{}}, nil
}

func (m *mockModelService) CreateModel(ctx context.Context, req models.CreateModelRequest) (*models.CreateModelResponse, error) {
	if m.createModelFunc != nil {
		return m.createModelFunc(ctx, req)
	}

	return &models.CreateModelResponse{ID: "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"}, nil
}

func setupModelRouter(svc repository.ModelServiceInterface, tm *auth.TokenManager) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	authMw := middleware.AuthMiddleware(tm, &repository.NoopTokenBlacklist{})
	h := NewModelHandler(svc)
	router.POST("/api/v1/models", authMw, h.CreateModel)
	router.GET("/api/v1/models", authMw, h.ListModels)
	router.GET("/api/v1/models/:id", authMw, h.GetModelByID)
	router.GET("/api/v1/models/:id/ps", authMw, h.ModelPS)
	router.GET("/api/v1/models/:id/resources", authMw, h.GetModelResources)
	router.POST("/api/v1/models/:id/keys", authMw, h.GenerateModelKey)
	router.DELETE("/api/v1/models/:id", authMw, h.DeleteModel)

	return router
}

// validModelPayload is a request that passes the handler's binding rules.
func validModelPayload() models.CreateModelRequest {
	return models.CreateModelRequest{
		DeploymentType: constants.DeploymentTypeLocal,
		ComponentType:  "llm",
		Name:           "granite-llm",
		ProviderID:     "vllm-spyre",
		Model:          "ibm-granite/granite-3.3-8b-instruct",
		Profile:        "compact-4k",
	}
}

func TestCreateModel(t *testing.T) {
	const (
		localID  = "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"
		remoteID = "c1d2e3f4-a5b6-7890-cdef-123456789abc"
	)

	tests := []struct {
		name string
		// rawBody, when set, is sent as is instead of the (mutated) valid payload.
		rawBody string
		mutate  func(*models.CreateModelRequest)
		noAuth  bool
		// svcErr is what the model service returns; when nil it returns wantID.
		svcErr error

		wantCode int
		// wantID is the id returned by the service and expected in the response body.
		wantID string
		// wantErr is the exact error message expected in the response body.
		wantErr string
		// wantErrContains is a fragment of the error message expected in the response body.
		wantErrContains string
		// wantAbsent is a fragment that must not appear anywhere in the response body.
		wantAbsent string
		// wantCalled is whether the request must reach the model service.
		wantCalled bool
		// checkReq inspects the request the service received.
		checkReq func(t *testing.T, req models.CreateModelRequest)
	}{
		{
			name:       "local model is accepted for background deployment",
			wantCode:   http.StatusAccepted,
			wantID:     localID,
			wantAbsent: "deployment_type", // the response carries only the id
			wantCalled: true,
			checkReq: func(t *testing.T, req models.CreateModelRequest) {
				assert.Equal(t, constants.DeploymentTypeLocal, req.DeploymentType)
				assert.Equal(t, "llm", req.ComponentType)
				assert.Equal(t, "granite-llm", req.Name)
				assert.Equal(t, "vllm-spyre", req.ProviderID)
				assert.Equal(t, "ibm-granite/granite-3.3-8b-instruct", req.Model)
				assert.Equal(t, "compact-4k", req.Profile)
				assert.Equal(t, "user-123", req.CreatedBy, "the creator comes from the token, not the body")
			},
		},
		{
			name: "remote model is created synchronously",
			mutate: func(r *models.CreateModelRequest) {
				r.DeploymentType = constants.DeploymentTypeRemote
				r.Name = "prod-watsonx"
				r.ProviderID = "watsonx"
				r.Model = "ibm/granite-4-h-small"
				r.Profile = ""
				r.Params = map[string]any{
					"api_base":   "https://us-south.ml.cloud.ibm.com",
					"project_id": "proj-1",
					"api_key":    "sk-test",
				}
			},
			wantCode:   http.StatusCreated,
			wantID:     remoteID,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.CreateModelRequest) {
				assert.Equal(t, constants.DeploymentTypeRemote, req.DeploymentType)
				assert.Equal(t, "prod-watsonx", req.Name)
				assert.Equal(t, "watsonx", req.ProviderID)
				assert.Equal(t, "ibm/granite-4-h-small", req.Model)
				assert.Equal(t, "sk-test", req.Params["api_key"])
			},
		},
		{
			name:     "missing token is unauthorized",
			noAuth:   true,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:            "malformed json is rejected",
			rawBody:         "{invalid json}",
			wantCode:        http.StatusBadRequest,
			wantErrContains: "Invalid request body",
		},
		{
			name:            "missing deployment_type is rejected",
			mutate:          func(r *models.CreateModelRequest) { r.DeploymentType = "" },
			wantCode:        http.StatusBadRequest,
			wantErrContains: "DeploymentType",
		},
		{
			name:            "unknown deployment_type is rejected",
			mutate:          func(r *models.CreateModelRequest) { r.DeploymentType = "cloud" },
			wantCode:        http.StatusBadRequest,
			wantErrContains: "DeploymentType",
		},
		{
			name:            "missing component_type is rejected",
			mutate:          func(r *models.CreateModelRequest) { r.ComponentType = "" },
			wantCode:        http.StatusBadRequest,
			wantErrContains: "ComponentType",
		},
		{
			name:            "missing provider_id is rejected",
			mutate:          func(r *models.CreateModelRequest) { r.ProviderID = "" },
			wantCode:        http.StatusBadRequest,
			wantErrContains: "ProviderID",
		},
		{
			name:            "missing model is rejected",
			mutate:          func(r *models.CreateModelRequest) { r.Model = "" },
			wantCode:        http.StatusBadRequest,
			wantErrContains: "Model",
		},
		{
			name:            "name shorter than 3 characters is rejected",
			mutate:          func(r *models.CreateModelRequest) { r.Name = "ab" },
			wantCode:        http.StatusBadRequest,
			wantErrContains: "Name",
		},
		{
			name:            "name longer than 100 characters is rejected",
			mutate:          func(r *models.CreateModelRequest) { r.Name = strings.Repeat("a", 101) },
			wantCode:        http.StatusBadRequest,
			wantErrContains: "Name",
		},
		{
			name:       "name at the maximum length is accepted",
			mutate:     func(r *models.CreateModelRequest) { r.Name = strings.Repeat("a", 100) },
			wantCode:   http.StatusAccepted,
			wantID:     localID,
			wantCalled: true,
		},
		{
			name: "connectivity failure keeps its 422 and message",
			svcErr: &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: "Health probe failed for remote model endpoint",
			},
			mutate:     func(r *models.CreateModelRequest) { r.DeploymentType = constants.DeploymentTypeRemote },
			wantCode:   http.StatusUnprocessableEntity,
			wantErr:    "Health probe failed for remote model endpoint",
			wantCalled: true,
		},
		{
			name: "name conflict keeps its 409 and message",
			svcErr: &validators.ValidationError{
				Code:    http.StatusConflict,
				Message: "A model with name \"granite-llm\" already exists",
			},
			wantCode:   http.StatusConflict,
			wantErr:    "A model with name \"granite-llm\" already exists",
			wantCalled: true,
		},
		{
			name:       "wrapped validation error keeps its status",
			svcErr:     fmt.Errorf("wrapped: %w", &validators.ValidationError{Code: http.StatusNotFound, Message: "worker not found"}),
			wantCode:   http.StatusNotFound,
			wantErr:    "worker not found",
			wantCalled: true,
		},
		{
			name:       "internal error is not leaked",
			svcErr:     errors.New("litellm returned status 500: secret upstream body"),
			mutate:     func(r *models.CreateModelRequest) { r.DeploymentType = constants.DeploymentTypeRemote },
			wantCode:   http.StatusInternalServerError,
			wantErr:    "Failed to create model",
			wantAbsent: "secret upstream body",
			wantCalled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called bool
				gotReq models.CreateModelRequest
			)

			svc := &mockModelService{
				createModelFunc: func(_ context.Context, req models.CreateModelRequest) (*models.CreateModelResponse, error) {
					called = true
					gotReq = req

					if tt.svcErr != nil {
						return nil, tt.svcErr
					}

					return &models.CreateModelResponse{ID: tt.wantID}, nil
				},
			}

			tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
			router := setupModelRouter(svc, tm)

			body := tt.rawBody
			if body == "" {
				payload := validModelPayload()
				if tt.mutate != nil {
					tt.mutate(&payload)
				}

				b, err := json.Marshal(payload)
				require.NoError(t, err)
				body = string(b)
			}

			req := httptest.NewRequest(http.MethodPost, "/api/v1/models", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")

			if !tt.noAuth {
				token, _, err := tm.GenerateAccessToken("user-123")
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+token)
			}

			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Equal(t, tt.wantCalled, called, "whether the request reached the model service")

			if tt.wantID != "" {
				var resp models.CreateModelResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
				assert.Equal(t, tt.wantID, resp.ID)
			}

			if tt.wantErr != "" || tt.wantErrContains != "" {
				var errResp ErrorResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))

				if tt.wantErr != "" {
					assert.Equal(t, tt.wantErr, errResp.Error)
				}

				if tt.wantErrContains != "" {
					assert.Contains(t, errResp.Error, tt.wantErrContains)
				}
			}

			if tt.wantAbsent != "" {
				assert.NotContains(t, w.Body.String(), tt.wantAbsent)
			}

			if tt.checkReq != nil {
				tt.checkReq(t, gotReq)
			}
		})
	}
}

func TestCreateModelStatus(t *testing.T) {
	tests := []struct {
		name           string
		deploymentType constants.DeploymentType
		want           int
	}{
		{"local deployments continue in the background", constants.DeploymentTypeLocal, http.StatusAccepted},
		{"remote registrations complete before responding", constants.DeploymentTypeRemote, http.StatusCreated},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, createModelStatus(tt.deploymentType))
		})
	}
}

func TestListModels(t *testing.T) {
	tests := []struct {
		name   string
		query  string
		noAuth bool
		// svcErr is what the model service returns; when nil it returns an empty page.
		svcErr error

		wantCode        int
		wantErrContains string
		wantAbsent      string
		// wantCalled is whether the request must reach the model service.
		wantCalled bool
		checkReq   func(t *testing.T, req models.ListModelsRequest)
	}{
		{
			name:       "defaults are applied and the owner comes from the token",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, 1, req.Page)
				assert.Equal(t, 20, req.PageSize)
				assert.Equal(t, "user-123", req.CreatedBy)
				assert.Empty(t, req.DeploymentType)
			},
		},
		{
			name:       "all filters are passed to the service",
			query:      "?component_type=llm&deployment_type=local&provider_id=vllm-spyre&model=ibm-granite/granite&status=Running&page=2&page_size=50",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, "llm", req.ComponentType)
				assert.Equal(t, constants.DeploymentTypeLocal, req.DeploymentType)
				assert.Equal(t, []string{"vllm-spyre"}, req.ProviderIDs)
				assert.Equal(t, []string{"ibm-granite/granite"}, req.Models)
				assert.Equal(t, []string{"Running"}, req.Statuses)
				assert.Equal(t, 2, req.Page)
				assert.Equal(t, 50, req.PageSize)
				assert.Equal(t, "user-123", req.CreatedBy)
			},
		},
		{
			name:       "q is passed to the service as the search term",
			query:      "?q=granite",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, "granite", req.Search)
			},
		},
		{
			name:       "repeated provider_id and model parameters are all passed",
			query:      "?provider_id=vllm-spyre&provider_id=watsonx&model=ibm/granite-4-h-small&model=ibm-granite/granite-3.3-8b-instruct",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, []string{"vllm-spyre", "watsonx"}, req.ProviderIDs)
				assert.Equal(t, []string{"ibm/granite-4-h-small", "ibm-granite/granite-3.3-8b-instruct"}, req.Models)
			},
		},
		{
			name:       "repeated status parameters are all passed",
			query:      "?status=Running&status=connected",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, []string{"Running", "connected"}, req.Statuses)
			},
		},
		{
			name:       "empty provider_id and model values are not filters",
			query:      "?provider_id=&model=&model=ibm/granite-4-h-small",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Empty(t, req.ProviderIDs)
				assert.Equal(t, []string{"ibm/granite-4-h-small"}, req.Models)
			},
		},
		{
			name:       "a created_by query parameter cannot override the token",
			query:      "?created_by=someone-else",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, "user-123", req.CreatedBy)
			},
		},
		{
			name:       "remote deployment type is accepted",
			query:      "?deployment_type=remote",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, constants.DeploymentTypeRemote, req.DeploymentType)
			},
		},
		{
			name:     "missing token is unauthorized and never reaches the service",
			noAuth:   true,
			wantCode: http.StatusUnauthorized,
		},
		{
			// Validating the deployment type is the service's job; the handler only forwards it.
			name:       "deployment_type is forwarded for the service to validate",
			query:      "?deployment_type=cloud",
			wantCode:   http.StatusOK,
			wantCalled: true,
			checkReq: func(t *testing.T, req models.ListModelsRequest) {
				assert.Equal(t, constants.DeploymentType("cloud"), req.DeploymentType)
			},
		},
		{
			name:            "page_size above the maximum is rejected",
			query:           "?page_size=101",
			wantCode:        http.StatusBadRequest,
			wantErrContains: "page_size",
		},
		{
			name:            "negative page is rejected",
			query:           "?page=-1",
			wantCode:        http.StatusBadRequest,
			wantErrContains: "page",
		},
		{
			name:       "validation error keeps its status",
			svcErr:     &validators.ValidationError{Code: http.StatusBadRequest, Message: "bad filter"},
			wantCode:   http.StatusBadRequest,
			wantCalled: true,

			wantErrContains: "bad filter",
		},
		{
			name:            "internal error is not leaked",
			svcErr:          errors.New("pq: connection refused to 10.0.0.5"),
			wantCode:        http.StatusInternalServerError,
			wantErrContains: "Failed to list models",
			wantAbsent:      "10.0.0.5",
			wantCalled:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called bool
				gotReq models.ListModelsRequest
			)

			svc := &mockModelService{
				listModelsFunc: func(_ context.Context, req models.ListModelsRequest) (*models.ModelListResponse, error) {
					called = true
					gotReq = req

					if tt.svcErr != nil {
						return nil, tt.svcErr
					}

					return &models.ModelListResponse{Data: []models.ModelListItem{}}, nil
				},
			}

			tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
			router := setupModelRouter(svc, tm)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/models"+tt.query, nil)

			if !tt.noAuth {
				token, _, err := tm.GenerateAccessToken("user-123")
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+token)
			}

			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Equal(t, tt.wantCalled, called, "whether the request reached the model service")

			if tt.wantErrContains != "" {
				var errResp ErrorResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
				assert.Contains(t, errResp.Error, tt.wantErrContains)
			}

			if tt.wantAbsent != "" {
				assert.NotContains(t, w.Body.String(), tt.wantAbsent)
			}

			if tt.checkReq != nil {
				tt.checkReq(t, gotReq)
			}
		})
	}
}

func TestListModels_ResponseShape(t *testing.T) {
	svc := &mockModelService{
		listModelsFunc: func(context.Context, models.ListModelsRequest) (*models.ModelListResponse, error) {
			return &models.ModelListResponse{
				Data: []models.ModelListItem{{ModelBase: models.ModelBase{
					ID:             "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f",
					DeploymentType: constants.DeploymentTypeRemote,
					Name:           "prod-watsonx",
					Provider:       types.ProviderInfo{ID: "watsonx", Name: "Watsonx"},
					Model:          "ibm/granite-4-h-small",
					Status:         "connected",
				}}},
			}, nil
		},
	}

	tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
	router := setupModelRouter(svc, tm)

	token, _, err := tm.GenerateAccessToken("user-123")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+token)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var raw struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	require.Len(t, raw.Data, 1)

	item := raw.Data[0]
	assert.Equal(t, "remote", item["deployment_type"])
	// Per the LLD, worker is present and null for a remote model.
	assert.Contains(t, item, "worker")
	assert.Nil(t, item["worker"])
	assert.Contains(t, item, "profile", "profile is present and null for a remote model")
	assert.Nil(t, item["profile"])
	assert.Contains(t, item, "connected_services")
}

func TestGetModelByID(t *testing.T) {
	const modelID = "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"

	tests := []struct {
		name            string
		path            string
		noAuth          bool
		svcErr          error
		wantCode        int
		wantCalled      bool
		wantErrContains string
		wantAbsent      string
	}{
		{name: "found", path: modelID, wantCode: http.StatusOK, wantCalled: true},
		{name: "malformed id", path: "not-a-uuid", wantCode: http.StatusBadRequest, wantErrContains: "Invalid model ID"},
		{name: "no token", path: modelID, noAuth: true, wantCode: http.StatusUnauthorized},
		{
			name:            "not found",
			path:            modelID,
			svcErr:          validators.NotFound("model not found"),
			wantCode:        http.StatusNotFound,
			wantCalled:      true,
			wantErrContains: "model not found",
		},
		{
			name:            "not the owner",
			path:            modelID,
			svcErr:          validators.Forbidden("user does not own this model"),
			wantCode:        http.StatusForbidden,
			wantCalled:      true,
			wantErrContains: "does not own",
		},
		{
			name:            "internal error is not leaked",
			path:            modelID,
			svcErr:          errors.New("pq: connection refused to 10.0.0.5"),
			wantCode:        http.StatusInternalServerError,
			wantCalled:      true,
			wantErrContains: "Failed to get model",
			wantAbsent:      "10.0.0.5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called   bool
				gotID    uuid.UUID
				gotOwner string
			)

			svc := &mockModelService{
				getModelFunc: func(_ context.Context, id uuid.UUID, createdBy string) (*models.ModelDetail, error) {
					called = true
					gotID = id
					gotOwner = createdBy

					if tt.svcErr != nil {
						return nil, tt.svcErr
					}

					return &models.ModelDetail{ModelBase: models.ModelBase{ID: id.String()}}, nil
				},
			}

			tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
			router := setupModelRouter(svc, tm)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/models/"+tt.path, nil)

			if !tt.noAuth {
				token, _, err := tm.GenerateAccessToken("user-123")
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+token)
			}

			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Equal(t, tt.wantCalled, called, "whether the request reached the model service")

			if tt.wantCalled {
				assert.Equal(t, modelID, gotID.String())
				assert.Equal(t, "user-123", gotOwner, "the owner comes from the token, not the request")
			}

			if tt.wantErrContains != "" {
				var errResp ErrorResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
				assert.Contains(t, errResp.Error, tt.wantErrContains)
			}

			if tt.wantAbsent != "" {
				assert.NotContains(t, w.Body.String(), tt.wantAbsent)
			}
		})
	}
}

func TestGetModelByID_ResponseShape(t *testing.T) {
	svc := &mockModelService{
		getModelFunc: func(_ context.Context, id uuid.UUID, _ string) (*models.ModelDetail, error) {
			return &models.ModelDetail{
				ModelBase: models.ModelBase{
					ID:             id.String(),
					DeploymentType: constants.DeploymentTypeRemote,
					Name:           "prod-watsonx",
					Provider:       types.ProviderInfo{ID: "watsonx", Name: "Watsonx"},
					Model:          "ibm/granite-4-h-small",
					Status:         "connected",
				},
				Endpoints:    []models.ModelEndpoint{{Type: "external", URL: "https://litellm.example.com"}},
				Applications: []models.ModelApplication{{ID: "a1", Name: "chatbot"}},
			}, nil
		},
	}

	tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
	router := setupModelRouter(svc, tm)

	token, _, err := tm.GenerateAccessToken("user-123")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models/7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f", nil)
	req.Header.Set("Authorization", "Bearer "+token)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))

	assert.Equal(t, "remote", raw["deployment_type"])
	assert.Contains(t, raw, "worker")
	assert.Nil(t, raw["worker"])
	assert.Contains(t, raw, "endpoints")
	assert.Contains(t, raw, "profile")
	assert.Nil(t, raw["profile"])
	assert.Len(t, raw["applications"], 1)
	assert.Contains(t, raw, "connected_services")
}

func TestModelPS(t *testing.T) {
	const modelID = "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"

	tests := []struct {
		name            string
		path            string
		noAuth          bool
		svcErr          error
		wantCode        int
		wantCalled      bool
		wantErrContains string
		wantAbsent      string
	}{
		{name: "found", path: modelID, wantCode: http.StatusOK, wantCalled: true},
		{name: "malformed id", path: "not-a-uuid", wantCode: http.StatusBadRequest, wantErrContains: "Invalid model ID"},
		{name: "no token", path: modelID, noAuth: true, wantCode: http.StatusUnauthorized},
		{
			name:            "not found",
			path:            modelID,
			svcErr:          validators.NotFound("model not found"),
			wantCode:        http.StatusNotFound,
			wantCalled:      true,
			wantErrContains: "model not found",
		},
		{
			name:            "not the owner",
			path:            modelID,
			svcErr:          validators.Forbidden("user does not own this model"),
			wantCode:        http.StatusForbidden,
			wantCalled:      true,
			wantErrContains: "does not own",
		},
		{
			name:            "worker unreachable",
			path:            modelID,
			svcErr:          validators.Unprocessable("cannot reach worker %q: %v", "default", "connection refused"),
			wantCode:        http.StatusUnprocessableEntity,
			wantCalled:      true,
			wantErrContains: "cannot reach worker",
		},
		{
			name:            "internal error is not leaked",
			path:            modelID,
			svcErr:          errors.New("pq: connection refused to 10.0.0.5"),
			wantCode:        http.StatusInternalServerError,
			wantCalled:      true,
			wantErrContains: "Failed to get model process status",
			wantAbsent:      "10.0.0.5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called   bool
				gotID    uuid.UUID
				gotOwner string
			)

			svc := &mockModelService{
				getModelPSFunc: func(_ context.Context, id uuid.UUID, createdBy string) (*models.ModelPSResponse, error) {
					called = true
					gotID = id
					gotOwner = createdBy

					if tt.svcErr != nil {
						return nil, tt.svcErr
					}

					return &models.ModelPSResponse{ID: id.String(), Pods: []types.Pod{}}, nil
				},
			}

			tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
			router := setupModelRouter(svc, tm)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/models/"+tt.path+"/ps", nil)

			if !tt.noAuth {
				token, _, err := tm.GenerateAccessToken("user-123")
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+token)
			}

			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Equal(t, tt.wantCalled, called, "whether the request reached the model service")

			if tt.wantCalled {
				assert.Equal(t, modelID, gotID.String())
				assert.Equal(t, "user-123", gotOwner, "the owner comes from the token, not the request")
			}

			if tt.wantErrContains != "" {
				var errResp ErrorResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
				assert.Contains(t, errResp.Error, tt.wantErrContains)
			}

			if tt.wantAbsent != "" {
				assert.NotContains(t, w.Body.String(), tt.wantAbsent)
			}
		})
	}
}

func TestModelPS_ResponseShape(t *testing.T) {
	svc := &mockModelService{
		getModelPSFunc: func(_ context.Context, id uuid.UUID, _ string) (*models.ModelPSResponse, error) {
			return &models.ModelPSResponse{
				ID:             id.String(),
				Name:           "granite-llm",
				DeploymentType: "local",
				Message:        "model is ready",
				ComponentType:  "llm",
				ProviderID:     "vllm-spyre",
				Model:          "ibm-granite/granite-3.3-8b-instruct",
				WorkerName:     "default",
				RuntimeType:    "podman",
				Pods: []types.Pod{
					{
						PodID:   "pod-1",
						PodName: "granite-llm-pod",
						Status:  types.Running,
						Healthy: true,
						Created: "2026-01-01T00:00:00Z",
						Containers: []types.PodContainer{
							{Name: "vllm", Status: types.Running, Healthy: true},
						},
					},
				},
			}, nil
		},
	}

	tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
	router := setupModelRouter(svc, tm)

	token, _, err := tm.GenerateAccessToken("user-123")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models/7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f/ps", nil)
	req.Header.Set("Authorization", "Bearer "+token)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))

	assert.Equal(t, "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f", raw["id"])
	assert.Equal(t, "granite-llm", raw["name"])
	assert.Equal(t, "local", raw["deployment_type"])
	assert.Equal(t, "model is ready", raw["message"])
	assert.Equal(t, "llm", raw["component_type"])
	assert.Equal(t, "vllm-spyre", raw["provider_id"])
	assert.Equal(t, "default", raw["worker_name"])
	assert.Equal(t, "podman", raw["runtime_type"])
	assert.NotContains(t, raw, "namespace", "namespace is omitted when empty")

	pods, ok := raw["pods"].([]any)
	require.True(t, ok)
	require.Len(t, pods, 1)

	pod, ok := pods[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "pod-1", pod["pod_id"])
	assert.Equal(t, "running", pod["status"])
	assert.Equal(t, true, pod["healthy"])
	assert.Len(t, pod["containers"], 1)
}

func TestModelPS_RemoteModelHasEmptyPods(t *testing.T) {
	svc := &mockModelService{
		getModelPSFunc: func(_ context.Context, id uuid.UUID, _ string) (*models.ModelPSResponse, error) {
			return &models.ModelPSResponse{
				ID:             id.String(),
				Name:           "prod-watsonx",
				DeploymentType: "remote",
				Pods:           []types.Pod{},
			}, nil
		},
	}

	tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
	router := setupModelRouter(svc, tm)

	token, _, err := tm.GenerateAccessToken("user-123")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models/7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f/ps", nil)
	req.Header.Set("Authorization", "Bearer "+token)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))

	assert.Equal(t, "remote", raw["deployment_type"])
	assert.Contains(t, raw, "pods")
	assert.Empty(t, raw["pods"], "remote models have no pods, but the field is still present")
	assert.NotContains(t, raw, "message", "message is omitted when empty")
	assert.NotContains(t, raw, "worker_name")
}

func TestGetModelResources(t *testing.T) {
	const modelID = "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"

	tests := []struct {
		name            string
		path            string
		svcErr          error
		wantCode        int
		wantCalled      bool
		wantErrContains string
		wantAbsent      string
	}{
		{name: "success", path: modelID, wantCode: http.StatusOK, wantCalled: true},
		{name: "invalid id never reaches the service", path: "not-a-uuid", wantCode: http.StatusBadRequest, wantErrContains: "Invalid model ID format"},
		{name: "not found", path: modelID, svcErr: validators.NotFound("model %q not found", modelID), wantCode: http.StatusNotFound, wantCalled: true, wantErrContains: "not found"},
		{name: "forbidden", path: modelID, svcErr: validators.Forbidden("user does not own this model"), wantCode: http.StatusForbidden, wantCalled: true, wantErrContains: "does not own"},
		{name: "worker unreachable", path: modelID, svcErr: validators.Unprocessable("cannot reach worker %q", "default"), wantCode: http.StatusUnprocessableEntity, wantCalled: true, wantErrContains: "cannot reach worker"},
		{name: "internal error is not leaked", path: modelID, svcErr: errors.New("pq: connection refused to 10.0.0.5"), wantCode: http.StatusInternalServerError, wantCalled: true, wantErrContains: "Failed to get model resources", wantAbsent: "10.0.0.5"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called   bool
				gotOwner string
			)

			svc := &mockModelService{
				getModelResourcesFunc: func(_ context.Context, _ uuid.UUID, createdBy string) (*types.ApplicationResourcesResponse, error) {
					called = true
					gotOwner = createdBy

					if tt.svcErr != nil {
						return nil, tt.svcErr
					}

					return &types.ApplicationResourcesResponse{
						CPU:          types.ApplicationCPUInfo{Total: 10, Used: 0.5},
						Memory:       types.ApplicationMemInfo{TotalBytes: 1024, UsedBytes: 512},
						Accelerators: map[string][]string{"ibm.com/spyre_pf": {"0000:01:00.0"}},
					}, nil
				},
			}

			tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
			router := setupModelRouter(svc, tm)

			token, _, err := tm.GenerateAccessToken("user-123")
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/models/"+tt.path+"/resources", nil)
			req.Header.Set("Authorization", "Bearer "+token)

			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Equal(t, tt.wantCalled, called, "whether the request reached the model service")

			if tt.wantCalled {
				assert.Equal(t, "user-123", gotOwner, "the owner comes from the token, not the request")
			}

			if tt.wantErrContains != "" {
				var errResp ErrorResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
				assert.Contains(t, errResp.Error, tt.wantErrContains)
			}

			if tt.wantAbsent != "" {
				assert.NotContains(t, w.Body.String(), tt.wantAbsent)
			}

			if tt.wantCode == http.StatusOK {
				var raw map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
				assert.Equal(t, map[string]any{"total_cpu": 10.0, "used_cpu": 0.5}, raw["cpu"])
				assert.Equal(t, map[string]any{"total_bytes": 1024.0, "used_bytes": 512.0}, raw["memory"])
				assert.Contains(t, raw["accelerators"], "ibm.com/spyre_pf")
			}
		})
	}
}

func TestGenerateModelKey(t *testing.T) {
	const modelID = "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"

	tests := []struct {
		name     string
		path     string
		noAuth   bool
		svcErr   error
		wantCode int
		wantErr  string
		wantCall bool
	}{
		{name: "key is generated", path: modelID, wantCode: http.StatusCreated, wantCall: true},
		{name: "missing token is unauthorized", path: modelID, noAuth: true, wantCode: http.StatusUnauthorized},
		{name: "malformed id is rejected", path: "not-a-uuid", wantCode: http.StatusBadRequest, wantErr: "Invalid model ID format"},
		{
			name:     "validation error keeps its status and message",
			path:     modelID,
			svcErr:   validators.NotFound("model not found"),
			wantCode: http.StatusNotFound,
			wantErr:  "model not found",
			wantCall: true,
		},
		{
			name:     "gateway failure is a 502",
			path:     modelID,
			svcErr:   validators.BadGateway("LiteLLM failed"),
			wantCode: http.StatusBadGateway,
			wantErr:  "LiteLLM failed",
			wantCall: true,
		},
		{
			name:     "internal error is hidden",
			path:     modelID,
			svcErr:   errors.New("db password leaked"),
			wantCode: http.StatusInternalServerError,
			wantErr:  "Failed to generate model key",
			wantCall: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called    bool
				gotID     uuid.UUID
				gotUserID string
			)

			svc := &mockModelService{
				generateModelKeyFunc: func(_ context.Context, id uuid.UUID, createdBy string) (*models.GenerateModelKeyResponse, error) {
					called, gotID, gotUserID = true, id, createdBy
					if tt.svcErr != nil {
						return nil, tt.svcErr
					}

					return &models.GenerateModelKeyResponse{Key: "sk-abc", Type: "public", Model: "ibm-granite/granite-3.3-8b-instruct"}, nil
				},
			}

			tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
			router := setupModelRouter(svc, tm)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/models/"+tt.path+"/keys", nil)
			if !tt.noAuth {
				token, _, err := tm.GenerateAccessToken("user-123")
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+token)
			}

			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Equal(t, tt.wantCall, called)

			if tt.wantErr != "" {
				var errResp ErrorResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
				assert.Equal(t, tt.wantErr, errResp.Error)
			}

			if tt.wantCode == http.StatusCreated {
				var resp models.GenerateModelKeyResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
				assert.Equal(t, "sk-abc", resp.Key)
				assert.Equal(t, "public", resp.Type)
				assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
				assert.Equal(t, modelID, gotID.String())
				assert.Equal(t, "user-123", gotUserID, "the creator comes from the token")
			}
		})
	}
}

func TestDeleteModel(t *testing.T) {
	const modelID = "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"

	accepted := &models.DeleteModelResponse{ID: modelID, Status: "Deleting", Message: "Undeploy initiated"}

	tests := []struct {
		name            string
		path            string
		noAuth          bool
		svcResp         *models.DeleteModelResponse
		svcErr          error
		wantCode        int
		wantCalled      bool
		wantErrContains string
		wantAbsent      string
	}{
		{name: "local accepted", path: modelID, svcResp: accepted, wantCode: http.StatusAccepted, wantCalled: true},
		{name: "remote no content", path: modelID, wantCode: http.StatusNoContent, wantCalled: true},
		{name: "malformed id", path: "not-a-uuid", wantCode: http.StatusBadRequest, wantErrContains: "Invalid model ID"},
		{name: "no token", path: modelID, noAuth: true, wantCode: http.StatusUnauthorized},
		{name: "not found", path: modelID, svcErr: validators.NotFound("model not found"), wantCode: http.StatusNotFound, wantCalled: true, wantErrContains: "model not found"},
		{name: "not the owner", path: modelID, svcErr: validators.Forbidden("user does not own this model"), wantCode: http.StatusForbidden, wantCalled: true, wantErrContains: "does not own"},
		{name: "in use", path: modelID, svcErr: validators.Conflict("model is in use by 1 service(s)"), wantCode: http.StatusConflict, wantCalled: true, wantErrContains: "in use"},
		{
			name:            "internal error is not leaked",
			path:            modelID,
			svcErr:          errors.New("litellm returned 500 at 10.0.0.5"),
			wantCode:        http.StatusInternalServerError,
			wantCalled:      true,
			wantErrContains: "Failed to delete model",
			wantAbsent:      "10.0.0.5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				called   bool
				gotID    uuid.UUID
				gotOwner string
			)

			svc := &mockModelService{
				deleteModelFunc: func(_ context.Context, id uuid.UUID, createdBy string) (*models.DeleteModelResponse, error) {
					called = true
					gotID = id
					gotOwner = createdBy

					return tt.svcResp, tt.svcErr
				},
			}

			tm := auth.NewTokenManager("test-secret-key-32-bytes-auth1", 15*time.Minute, 24*time.Hour)
			router := setupModelRouter(svc, tm)

			req := httptest.NewRequest(http.MethodDelete, "/api/v1/models/"+tt.path, nil)

			if !tt.noAuth {
				token, _, err := tm.GenerateAccessToken("user-123")
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+token)
			}

			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Equal(t, tt.wantCalled, called, "whether the request reached the model service")

			if tt.wantCalled {
				assert.Equal(t, modelID, gotID.String())
				assert.Equal(t, "user-123", gotOwner, "the owner comes from the token, not the request")
			}

			if tt.wantErrContains != "" {
				var errResp ErrorResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
				assert.Contains(t, errResp.Error, tt.wantErrContains)
			}

			if tt.wantAbsent != "" {
				assert.NotContains(t, w.Body.String(), tt.wantAbsent)
			}

			switch tt.wantCode {
			case http.StatusNoContent:
				assert.Empty(t, w.Body.String())
			case http.StatusAccepted:
				var got models.DeleteModelResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
				assert.Equal(t, *accepted, got)
			}
		})
	}
}
