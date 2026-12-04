package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-resty/resty/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
)

func newTestModelClient(t *testing.T, handler http.HandlerFunc) *ModelClient {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &ModelClient{client: &Client{httpClient: resty.New().SetBaseURL(srv.URL)}}
}

func TestModelClient_ListModels(t *testing.T) {
	var gotQuery map[string][]string
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		assert.Equal(t, "/api/v1/models", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"abc","name":"granite-llm","deployment_type":"local"}],"pagination":{"page":1,"has_next":false}}`))
	})

	models, err := mc.ListModels(context.Background(), &ListModelsParams{Search: "gran"})
	require.NoError(t, err)

	require.Len(t, models, 1)
	assert.Equal(t, "granite-llm", models[0].Name)
	assert.Equal(t, []string{"1"}, gotQuery["page"])
	assert.Equal(t, []string{"100"}, gotQuery["page_size"])
	assert.Equal(t, []string{"gran"}, gotQuery["q"])
}

func TestModelClient_GetModel(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/models/abc", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"abc","name":"granite-llm","applications":[{"id":"1","name":"my-app"}]}`))
	})

	detail, err := mc.GetModel(context.Background(), "abc")
	require.NoError(t, err)

	assert.Equal(t, "granite-llm", detail.Name)
	require.Len(t, detail.Applications, 1)
	assert.Equal(t, "my-app", detail.Applications[0].Name)
}

func TestModelClient_GetModelWithRefresh(t *testing.T) {
	t.Run("success without refresh", func(t *testing.T) {
		mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v1/models/abc", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"abc","name":"granite-llm"}`))
		})

		detail, err := mc.GetModelWithRefresh(context.Background(), "abc")
		require.NoError(t, err)
		assert.Equal(t, "granite-llm", detail.Name)
	})

	t.Run("401 refreshes token and retries", func(t *testing.T) {
		var modelCalls int
		var srvURL string

		tmp := t.TempDir()
		t.Setenv("HOME", tmp)
		t.Setenv("XDG_CONFIG_HOME", tmp)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/auth/refresh" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"access_token":"new-token","refresh_token":"new-refresh","expires_in":3600}`))
				return
			}
			if r.URL.Path == "/api/v1/models/abc" {
				modelCalls++
				if modelCalls == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"abc","name":"granite-llm"}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		srvURL = srv.URL

		client := &Client{
			serverURL:  srvURL,
			httpClient: resty.New().SetBaseURL(srvURL),
			creds: config.Credentials{
				ServerURL:    srvURL,
				AccessToken:  "old-token",
				RefreshToken: "refresh-token",
			},
		}
		mc := &ModelClient{client: client}

		detail, err := mc.GetModelWithRefresh(context.Background(), "abc")
		require.NoError(t, err)
		assert.Equal(t, "granite-llm", detail.Name)
		assert.Equal(t, 2, modelCalls)
	})

	t.Run("401 refresh failure returns error", func(t *testing.T) {
		var srvURL string

		tmp := t.TempDir()
		t.Setenv("HOME", tmp)
		t.Setenv("XDG_CONFIG_HOME", tmp)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/auth/refresh" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid refresh token"}`))
				return
			}
			if r.URL.Path == "/api/v1/models/abc" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		srvURL = srv.URL

		client := &Client{
			serverURL:  srvURL,
			httpClient: resty.New().SetBaseURL(srvURL),
			creds: config.Credentials{
				ServerURL:    srvURL,
				AccessToken:  "old-token",
				RefreshToken: "refresh-token",
			},
		}
		mc := &ModelClient{client: client}

		_, err := mc.GetModelWithRefresh(context.Background(), "abc")
		require.Error(t, err)
	})
}

func TestModelClient_DeleteModel_Local(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/api/v1/models/abc", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"abc","status":"Deleting","message":"Undeploy initiated"}`))
	})

	resp, err := mc.DeleteModel(context.Background(), "abc")
	require.NoError(t, err)

	require.NotNil(t, resp)
	assert.Equal(t, "abc", resp.ID)
	assert.Equal(t, "Undeploy initiated", resp.Message)
}

func TestModelClient_DeleteModel_Remote(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	resp, err := mc.DeleteModel(context.Background(), "abc")
	require.NoError(t, err)

	assert.Nil(t, resp)
}

func TestModelClient_DeleteModel_ErrorMapping(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict} {
		mc := newTestModelClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		})

		_, err := mc.DeleteModel(context.Background(), "abc")

		var httpErr *HTTPError
		require.True(t, errors.As(err, &httpErr))
		assert.Equal(t, code, httpErr.StatusCode)
	}
}

func TestModelClient_ErrorMapping(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound} {
		mc := newTestModelClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		})

		_, err := mc.GetModel(context.Background(), "abc")

		var httpErr *HTTPError
		require.True(t, errors.As(err, &httpErr))
		assert.Equal(t, code, httpErr.StatusCode)
	}
}
func TestModelClient_ListModels_Filters(t *testing.T) {
	var gotQuery map[string][]string
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[],"pagination":{"page":1,"has_next":false}}`))
	})

	_, err := mc.ListModels(context.Background(), &ListModelsParams{
		ComponentType:  "llm",
		DeploymentType: "local",
		ProviderIDs:    []string{"vllm-spyre", "watsonx"},
		Statuses:       []string{"Running"},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"llm"}, gotQuery["component_type"])
	assert.Equal(t, []string{"local"}, gotQuery["deployment_type"])
	assert.Equal(t, []string{"vllm-spyre", "watsonx"}, gotQuery["provider_id"])
	assert.Equal(t, []string{"Running"}, gotQuery["status"])
	assert.NotContains(t, gotQuery, "q")
}

func TestModelClient_GetModelPS(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/models/abc/ps", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"abc","name":"granite-llm","worker_name":"lpar-1","pods":[{"pod_id":"p1","pod_name":"vllm"}]}`))
	})

	ps, err := mc.GetModelPS(context.Background(), "abc")
	require.NoError(t, err)

	assert.Equal(t, "granite-llm", ps.Name)
	assert.Equal(t, "lpar-1", ps.WorkerName)
	require.Len(t, ps.Pods, 1)
	assert.Equal(t, "vllm", ps.Pods[0].PodName)
}

func TestModelClient_GetModelPS_Error(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"cannot reach worker"}`))
	})

	_, err := mc.GetModelPS(context.Background(), "abc")

	var httpErr *HTTPError
	require.True(t, errors.As(err, &httpErr))
	assert.Equal(t, http.StatusUnprocessableEntity, httpErr.StatusCode)
}

func TestModelClient_GenerateModelKey(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/models/abc/keys", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"key":"sk-abc","type":"public","model":"ibm-granite/granite-3.3-8b-instruct"}`))
	})

	resp, err := mc.GenerateModelKey(context.Background(), "abc")
	require.NoError(t, err)

	require.NotNil(t, resp)
	assert.Equal(t, "sk-abc", resp.Key)
	assert.Equal(t, "public", resp.Type)
	assert.Equal(t, "ibm-granite/granite-3.3-8b-instruct", resp.Model)
}

func TestModelClient_GenerateModelKey_EscapesID(t *testing.T) {
	var gotPath string
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"key":"sk-abc"}`))
	})

	_, err := mc.GenerateModelKey(context.Background(), "a/b")
	require.NoError(t, err)

	assert.Equal(t, "/api/v1/models/a%2Fb/keys", gotPath)
}

func TestModelClient_GenerateModelKey_ErrorMapping(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity} {
		mc := newTestModelClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		})

		resp, err := mc.GenerateModelKey(context.Background(), "abc")

		assert.Nil(t, resp)

		var httpErr *HTTPError
		require.True(t, errors.As(err, &httpErr))
		assert.Equal(t, code, httpErr.StatusCode)
		assert.Equal(t, "nope", httpErr.Message)
	}
}

func TestModelClient_CreateModel_Local(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/models", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f"}`))
	})

	req := &CreateModelRequest{
		DeploymentType: ModelDeploymentLocal,
		ComponentType:  "llm",
		Name:           "granite-llm",
		ProviderID:     "vllm-spyre",
		Model:          "ibm-granite/granite-3.3-8b-instruct",
		Profile:        "compact-4k",
	}

	resp, err := mc.CreateModel(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "7f3a1c2d-8e4b-4f5a-9d6e-1a2b3c4d5e6f", resp.ID)
}

func TestModelClient_CreateModel_Remote(t *testing.T) {
	mc := newTestModelClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/models", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"c1d2e3f4-a5b6-7890-cdef-123456789abc"}`))
	})

	req := &CreateModelRequest{
		DeploymentType: ModelDeploymentRemote,
		ComponentType:  "llm",
		Name:           "prod-watsonx",
		ProviderID:     "watsonx",
		Model:          "ibm/granite-4-h-small",
		Params: map[string]any{
			"api_base":   "https://us-south.ml.cloud.ibm.com",
			"project_id": "proj-1",
			"api_key":    "key-1",
		},
	}

	resp, err := mc.CreateModel(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "c1d2e3f4-a5b6-7890-cdef-123456789abc", resp.ID)
}

func TestModelClient_CreateModel_ErrorMapping(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity} {
		mc := newTestModelClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":"bad request"}`))
		})

		resp, err := mc.CreateModel(context.Background(), &CreateModelRequest{})

		assert.Nil(t, resp)

		var httpErr *HTTPError
		require.True(t, errors.As(err, &httpErr))
		assert.Equal(t, code, httpErr.StatusCode)
		assert.Equal(t, "bad request", httpErr.Message)
	}
}
