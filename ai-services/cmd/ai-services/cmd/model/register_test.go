package model

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogConfig "github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
)

// resolveAndBuild runs the same steps as the register command's RunE before the request is sent:
// resolve the deployment type, validate the flags, then build the request.
func resolveAndBuild(opts registerOptions) (*catalogClient.CreateModelRequest, error) {
	depType, err := resolveDeploymentType(opts)
	if err != nil {
		return nil, err
	}

	if err := validateDeploymentFlags(depType, opts); err != nil {
		return nil, err
	}

	return buildCreateModelRequest(opts, depType)
}

// stubPromptAPIKey replaces the API key prompt for the duration of the test and returns a counter of prompts.
func stubPromptAPIKey(t *testing.T, key string) *int {
	t.Helper()

	calls := 0
	orig := promptAPIKey
	promptAPIKey = func() (string, error) {
		calls++

		return key, nil
	}
	t.Cleanup(func() { promptAPIKey = orig })

	return &calls
}

func setupRegisterServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	require.NoError(t, catalogConfig.Save(catalogConfig.Credentials{
		ServerURL:         srv.URL,
		AccessToken:       "token",
		RefreshToken:      "refresh",
		AccessTokenExpiry: time.Now().Add(time.Hour),
	}))

	return srv
}

func TestBuildCreateModelRequest_Local(t *testing.T) {
	opts := registerOptions{
		name:           "granite-llm",
		componentType:  "llm",
		provider:       "vllm-spyre",
		model:          "ibm-granite/granite-3.3-8b-instruct",
		profile:        "compact-4k",
		deploymentType: "local",
		worker:         "lpar-1",
		rawParams:      []string{"maxModelLen=4096", "foo=bar"},
	}

	req, err := resolveAndBuild(opts)
	require.NoError(t, err)
	require.NotNil(t, req)

	assert.Equal(t, "local", req.DeploymentType)
	assert.Equal(t, "llm", req.ComponentType)
	assert.Equal(t, "granite-llm", req.Name)
	assert.Equal(t, "vllm-spyre", req.ProviderID)
	assert.Equal(t, "ibm-granite/granite-3.3-8b-instruct", req.Model)
	assert.Equal(t, "compact-4k", req.Profile)
	assert.Equal(t, "lpar-1", req.WorkerName)
	assert.Equal(t, "4096", req.Params["maxModelLen"])
	assert.Equal(t, "bar", req.Params["foo"])
	assert.NotContains(t, req.Params, "apiKey")
}

func TestBuildCreateModelRequest_Local_NoProfile(t *testing.T) {
	opts := registerOptions{
		name:          "granite-llm",
		componentType: "llm",
		provider:      "vllm-spyre",
		model:         "ibm-granite/granite-3.3-8b-instruct",
	}

	req, err := resolveAndBuild(opts)
	require.NoError(t, err)
	assert.Equal(t, catalogClient.ModelDeploymentLocal, req.DeploymentType)
	assert.Empty(t, req.Profile)
}

func TestBuildCreateModelRequest_Remote(t *testing.T) {
	opts := registerOptions{
		name:           "prod-watsonx",
		componentType:  "llm",
		provider:       "watsonx",
		model:          "ibm/granite-4-h-small",
		deploymentType: "remote",
		rawParams:      []string{"api_base=https://us-south.ml.cloud.ibm.com", "project_id=proj-123"},
		apiKey:         true,
	}

	prompts := stubPromptAPIKey(t, "wx-key")

	req, err := resolveAndBuild(opts)
	require.NoError(t, err)
	require.NotNil(t, req)

	assert.Equal(t, "remote", req.DeploymentType)
	assert.Equal(t, "llm", req.ComponentType)
	assert.Equal(t, "prod-watsonx", req.Name)
	assert.Equal(t, "watsonx", req.ProviderID)
	assert.Equal(t, "ibm/granite-4-h-small", req.Model)
	assert.Empty(t, req.Profile)
	assert.Empty(t, req.WorkerName)
	assert.Equal(t, "https://us-south.ml.cloud.ibm.com", req.Params["api_base"])
	assert.Equal(t, "proj-123", req.Params["project_id"])
	assert.Equal(t, "wx-key", req.Params["api_key"])
	assert.Equal(t, 1, *prompts)
}

func TestBuildCreateModelRequest_NoPromptOnInvalidInput(t *testing.T) {
	prompts := stubPromptAPIKey(t, "wx-key")

	invalid := []registerOptions{
		{provider: "watsonx", deploymentType: "remote", apiKey: true, profile: "compact-4k"},
		{provider: "watsonx", deploymentType: "remote", apiKey: true, worker: "lpar-1"},
		{provider: "watsonx", deploymentType: "local", apiKey: true},
		{provider: "watsonx", deploymentType: "kubernetes", apiKey: true},
		{provider: "watsonx", apiKey: true, rawParams: []string{"no-equals-sign"}},
		{provider: "vllm-cpu", apiKey: true},
	}
	for _, opts := range invalid {
		_, err := resolveAndBuild(opts)
		require.Error(t, err)
	}

	assert.Zero(t, *prompts, "the API key must not be prompted when validation fails")
}

func TestBuildCreateModelRequest_APIKeyFlag(t *testing.T) {
	t.Run("hosted_vllm without --api-key does not prompt", func(t *testing.T) {
		prompts := stubPromptAPIKey(t, "unused")

		req, err := resolveAndBuild(registerOptions{provider: "hosted_vllm"})
		require.NoError(t, err)

		assert.Zero(t, *prompts)
		assert.NotContains(t, req.Params, "api_key")
	})

	t.Run("hosted_vllm with --api-key prompts and sends the key", func(t *testing.T) {
		prompts := stubPromptAPIKey(t, "vllm-key")

		req, err := resolveAndBuild(registerOptions{provider: "hosted_vllm", apiKey: true})
		require.NoError(t, err)

		assert.Equal(t, 1, *prompts)
		assert.Equal(t, "vllm-key", req.Params["api_key"])
	})

	t.Run("watsonx without --api-key does not prompt", func(t *testing.T) {
		prompts := stubPromptAPIKey(t, "unused")

		req, err := resolveAndBuild(registerOptions{provider: "watsonx"})
		require.NoError(t, err)

		assert.Zero(t, *prompts)
		assert.NotContains(t, req.Params, "api_key")
	})

	t.Run("local model with --api-key is rejected before prompting", func(t *testing.T) {
		prompts := stubPromptAPIKey(t, "unused")

		_, err := resolveAndBuild(registerOptions{provider: "vllm-spyre", apiKey: true})
		require.Error(t, err)

		assert.Contains(t, err.Error(), `flag "--api-key" is not applicable for local models`)
		assert.Zero(t, *prompts)
	})

	t.Run("prompt failure is returned", func(t *testing.T) {
		orig := promptAPIKey
		promptAPIKey = func() (string, error) { return "", errors.New("API key must not be empty") }
		t.Cleanup(func() { promptAPIKey = orig })

		_, err := resolveAndBuild(registerOptions{provider: "watsonx", apiKey: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "API key must not be empty")
	})
}

func TestBuildCreateModelRequest_Remote_Inference(t *testing.T) {
	stubPromptAPIKey(t, "wx-key")

	// Watsonx provider infers remote
	optsWx := registerOptions{
		name:          "prod-watsonx",
		componentType: "llm",
		provider:      "watsonx",
		model:         "ibm/granite-4-h-small",
		apiKey:        true,
	}
	reqWx, err := resolveAndBuild(optsWx)
	require.NoError(t, err)
	assert.Equal(t, "remote", reqWx.DeploymentType)

	// hosted_vllm provider infers remote
	optsVllm := registerOptions{
		name:          "ext-vllm",
		componentType: "llm",
		provider:      "hosted_vllm",
		model:         "ibm-granite/granite-3.3-8b-instruct",
	}
	reqVllm, err := resolveAndBuild(optsVllm)
	require.NoError(t, err)
	assert.Equal(t, "remote", reqVllm.DeploymentType)

	// Local provider defaults to local
	optsCpu := registerOptions{
		name:          "embed-cpu",
		componentType: "embedding",
		provider:      "vllm-cpu",
		model:         "ibm-granite/granite-embedding-125m-english",
		profile:       "standard",
	}
	reqCpu, err := resolveAndBuild(optsCpu)
	require.NoError(t, err)
	assert.Equal(t, "local", reqCpu.DeploymentType)
}

func TestBuildCreateModelRequest_UnsupportedProviderAsRemote(t *testing.T) {
	for _, provider := range []string{"vllm-cpu", "vllm-spyre", "unknown"} {
		opts := registerOptions{
			name:           "local-as-remote",
			componentType:  "llm",
			provider:       provider,
			model:          "ibm/granite-4-h-small",
			deploymentType: "remote",
		}
		_, err := resolveAndBuild(opts)
		require.Error(t, err, provider)
		assert.Contains(t, err.Error(), "is not supported for remote deployment: must be one of watsonx, hosted_vllm", provider)
	}
}

func TestBuildCreateModelRequest_UnsupportedProviderAsLocal(t *testing.T) {
	for _, provider := range []string{"watsonx", "hosted_vllm", "unknown"} {
		opts := registerOptions{
			name:           "remote-as-local",
			componentType:  "llm",
			provider:       provider,
			model:          "ibm/granite-4-h-small",
			deploymentType: "local",
		}
		_, err := resolveAndBuild(opts)
		require.Error(t, err, provider)
		assert.Contains(t, err.Error(), "is not supported for local deployment: must be one of vllm-cpu, vllm-spyre", provider)
	}
}

func TestBuildCreateModelRequest_Remote_InvalidFlags(t *testing.T) {
	// Profile on remote model
	opts1 := registerOptions{
		name:           "prod-watsonx",
		componentType:  "llm",
		provider:       "watsonx",
		model:          "ibm/granite-4-h-small",
		deploymentType: "remote",
		profile:        "compact-4k",
		apiKey:         true,
	}
	_, err := resolveAndBuild(opts1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"--profile" is not applicable for remote models`)

	// Worker on remote model
	opts2 := registerOptions{
		name:           "prod-watsonx",
		componentType:  "llm",
		provider:       "watsonx",
		model:          "ibm/granite-4-h-small",
		deploymentType: "remote",
		worker:         "lpar-1",
		apiKey:         true,
	}
	_, err = resolveAndBuild(opts2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"--worker" is not applicable for remote models`)
}

func TestBuildCreateModelRequest_InvalidDeploymentType(t *testing.T) {
	opts := registerOptions{
		name:           "test",
		componentType:  "llm",
		provider:       "vllm-cpu",
		model:          "ibm-granite/granite-3.3-8b-instruct",
		deploymentType: "kubernetes",
	}
	_, err := resolveAndBuild(opts)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid deployment-type 'kubernetes'")
}

func TestBuildCreateModelRequest_InvalidParamsFormat(t *testing.T) {
	opts := registerOptions{
		name:          "test",
		componentType: "llm",
		provider:      "watsonx",
		model:         "ibm/granite-4-h-small",
		rawParams:     []string{"no-equals-sign"},
		apiKey:        true,
	}
	_, err := resolveAndBuild(opts)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid params format")
}

func TestRegisterError(t *testing.T) {
	httpErr := func(code int, msg string) error {
		return &catalogClient.HTTPError{StatusCode: code, Message: msg}
	}

	assert.EqualError(t, registerError("m", httpErr(http.StatusBadRequest, "bad field")), "invalid request: bad field")
	assert.EqualError(t, registerError("m", httpErr(http.StatusConflict, "already exists")), "model 'm' conflict: already exists")
	assert.EqualError(t, registerError("m", httpErr(http.StatusUnprocessableEntity, "probe failed")), "connectivity check failed for model 'm': probe failed")
	assert.EqualError(t, registerError("m", httpErr(http.StatusInternalServerError, "server crash")), "failed to register model 'm': HTTP 500: server crash")
	assert.EqualError(t, registerError("m", errors.New("network down")), "failed to register model: network down")
}

func TestWaitForModelReady_Running(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 10 * time.Millisecond
	modelPollTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	attempts := 0
	setupRegisterServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/models/model-123", r.URL.Path)
		attempts++
		w.Header().Set("Content-Type", "application/json")
		if attempts < 2 {
			_, _ = w.Write([]byte(`{"id":"model-123","status":"Deploying","message":"Pod starting"}`))
		} else {
			_, _ = w.Write([]byte(`{"id":"model-123","status":"Running","message":"Model running"}`))
		}
	})

	client, err := catalogClient.NewModelClient(context.Background())
	require.NoError(t, err)
	err = waitForModelReady(context.Background(), client, "model-123", "granite-llm")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, attempts, 2)
}

func TestWaitForModelReady_Error(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 10 * time.Millisecond
	modelPollTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	setupRegisterServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"model-123","status":"Error","message":"OOM killed"}`))
	})

	client, err := catalogClient.NewModelClient(context.Background())
	require.NoError(t, err)
	err = waitForModelReady(context.Background(), client, "model-123", "granite-llm")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model 'granite-llm' deployment failed: OOM killed")
}

func TestWaitForModelReady_Deleting(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 10 * time.Millisecond
	modelPollTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	setupRegisterServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"model-123","status":"Deleting","message":"Deleting"}`))
	})

	client, err := catalogClient.NewModelClient(context.Background())
	require.NoError(t, err)
	err = waitForModelReady(context.Background(), client, "model-123", "granite-llm")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model 'granite-llm' is being deleted")
}

func TestWaitForModelReady_Timeout(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 10 * time.Millisecond
	modelPollTimeout = 50 * time.Millisecond
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	setupRegisterServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"model-123","status":"Deploying","message":"Deploying"}`))
	})

	client, err := catalogClient.NewModelClient(context.Background())
	require.NoError(t, err)
	err = waitForModelReady(context.Background(), client, "model-123", "granite-llm")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timeout waiting for model 'granite-llm' to be ready")
}
func TestWaitForModelReady_ClientErrorFailsFast(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 10 * time.Millisecond
	modelPollTimeout = 5 * time.Second
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	setupRegisterServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"model not found"}`))
	})

	client, err := catalogClient.NewModelClient(context.Background())
	require.NoError(t, err)

	start := time.Now()
	err = waitForModelReady(context.Background(), client, "model-123", "granite-llm")
	require.Error(t, err)
	assert.Less(t, time.Since(start), modelPollTimeout)
	assert.Contains(t, err.Error(), "failed to get status of model 'granite-llm'")
	assert.NotContains(t, err.Error(), "timeout")

	var httpErr *catalogClient.HTTPError
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusNotFound, httpErr.StatusCode)
}

func TestWaitForModelReady_RefreshTokenSuccess(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 10 * time.Millisecond
	modelPollTimeout = 5 * time.Second
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	var modelCalls int
	setupRegisterServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/auth/refresh" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"access_token":"new-token","refresh_token":"new-refresh","expires_in":3600}`))
			return
		}
		if r.URL.Path == "/api/v1/models/model-123" {
			modelCalls++
			if modelCalls == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"model-123","status":"Running"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	client, err := catalogClient.NewModelClient(context.Background())
	require.NoError(t, err)

	err = waitForModelReady(context.Background(), client, "model-123", "granite-llm")
	require.NoError(t, err)
	assert.Equal(t, 2, modelCalls)
}

func TestWaitForModelReady_ContextCancelled(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 50 * time.Millisecond
	modelPollTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	setupRegisterServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"model-123","status":"Deploying","message":"Deploying"}`))
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	client, err := catalogClient.NewModelClient(context.Background())
	require.NoError(t, err)
	err = waitForModelReady(ctx, client, "model-123", "granite-llm")
	require.ErrorIs(t, err, context.Canceled)
}

func TestRunRegister_Remote_Success(t *testing.T) {
	setupRegisterServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"c1d2e3f4-a5b6-7890-cdef-123456789abc"}`))

			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	stubPromptAPIKey(t, "k1")

	opts := registerOptions{
		name:           "prod-watsonx",
		componentType:  "llm",
		provider:       "watsonx",
		model:          "ibm/granite-4-h-small",
		deploymentType: "remote",
		rawParams:      []string{"api_base=https://us-south.ml.cloud.ibm.com", "project_id=p1"},
		apiKey:         true,
	}

	err := runRegister(context.Background(), opts, "remote")
	require.NoError(t, err)
}

func TestRunRegister_Local_Success(t *testing.T) {
	origInterval, origTimeout := modelPollInterval, modelPollTimeout
	modelPollInterval = 10 * time.Millisecond
	modelPollTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		modelPollInterval, modelPollTimeout = origInterval, origTimeout
	})

	setupRegisterServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/models" {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"m1"}`))

			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/models/m1") {
			_, _ = w.Write([]byte(`{"id":"m1","status":"Running","message":"Model running"}`))

			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	opts := registerOptions{
		name:           "granite-llm",
		componentType:  "llm",
		provider:       "vllm-spyre",
		model:          "ibm-granite/granite-3.3-8b-instruct",
		profile:        "compact-4k",
		deploymentType: "local",
	}

	err := runRegister(context.Background(), opts, "local")
	require.NoError(t, err)
}

func TestRunRegister_CreateError(t *testing.T) {
	setupRegisterServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid model profile"}`))
	})

	opts := registerOptions{
		name:           "granite-llm",
		componentType:  "llm",
		provider:       "vllm-spyre",
		model:          "ibm-granite/granite-3.3-8b-instruct",
		profile:        "compact-4k",
		deploymentType: "local",
	}

	err := runRegister(context.Background(), opts, "local")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid request: invalid model profile")
}

func TestNewRegisterCmd(t *testing.T) {
	cmd := newRegisterCmd()
	assert.Equal(t, "register [name]", cmd.Use)
	assert.Equal(t, "Register a model", cmd.Short)

	// Check flags
	assert.NotNil(t, cmd.Flag("type"))
	assert.NotNil(t, cmd.Flag("provider"))
	assert.NotNil(t, cmd.Flag("model"))
	assert.NotNil(t, cmd.Flag("profile"))
	assert.NotNil(t, cmd.Flag("deployment-type"))
	assert.NotNil(t, cmd.Flag("worker"))
	require.NotNil(t, cmd.Flag("api-key"))
	assert.Equal(t, "bool", cmd.Flag("api-key").Value.Type())
	assert.NotNil(t, cmd.Flag("params"))
}

func TestModelCmd_HasRegister(t *testing.T) {
	cmd, _, err := ModelCmd().Find([]string{"register"})
	assert.NoError(t, err)
	assert.Equal(t, "register", cmd.Name())
}
