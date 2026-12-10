package resources

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/worker/workertest"
	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	clitemplates "github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/mock"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newProvider(t *testing.T) *catalog.CatalogProvider {
	t.Helper()

	provider, err := catalog.NewCatalogProvider(nil)
	require.NoError(t, err)

	return provider
}

// loadAllocation returns the resources the provider's runtime metadata.yaml reserves.
func loadAllocation(t *testing.T, provider *catalog.CatalogProvider, runtimeType, componentType, providerID string) *clitemplates.RuntimeResources {
	t.Helper()

	scoped, err := provider.WithRuntime(runtimeType)
	require.NoError(t, err)

	metadata, err := scoped.LoadComponentRuntimeMetadata(componentType, providerID)
	require.NoError(t, err)
	require.NotNil(t, metadata.Resources)

	return metadata.Resources
}

func TestGetResources_RemoteModelReportsZeros(t *testing.T) {
	row := &dbrepo.ModelRow{
		ID:             uuid.New(),
		DeploymentType: catalogconstants.DeploymentTypeRemote,
		ComponentType:  "llm",
		Provider:       "watsonx",
	}

	getter := New(&workertest.Resolver{Err: errors.New("must not be contacted")}, newProvider(t))
	resp, err := getter.GetResources(t.Context(), row)

	require.NoError(t, err)
	assert.Zero(t, resp.CPU.Total)
	assert.Zero(t, resp.CPU.Used)
	assert.Zero(t, resp.Memory.TotalBytes)
	assert.Zero(t, resp.Memory.UsedBytes)
	assert.NotNil(t, resp.Accelerators)
	assert.Empty(t, resp.Accelerators)
}

func TestGetResources_LocalModel_Podman(t *testing.T) {
	modelID := uuid.New()
	mockRT := mock.New(runtimeTypes.RuntimeTypePodman)

	podManifest := `
apiVersion: v1
kind: Pod
metadata:
  name: llm-pod
  labels:
    ` + constants.ApplicationTemplateKey + `: ` + modelID.String() + `
spec:
  containers:
  - name: vllm
    image: vllm:latest
`
	_, err := mockRT.CreatePod(t.Context(), strings.NewReader(podManifest), nil)
	require.NoError(t, err)

	row := &dbrepo.ModelRow{
		ID:                modelID,
		DeploymentType:    catalogconstants.DeploymentTypeLocal,
		ComponentType:     "llm",
		Provider:          "vllm-cpu",
		WorkerName:        "Local",
		WorkerRuntimeType: "podman",
	}

	provider := newProvider(t)
	getter := New(&workertest.Resolver{Runtime: mockRT}, provider)
	resp, err := getter.GetResources(t.Context(), row)

	require.NoError(t, err)
	// The allocation comes from the provider's podman metadata.yaml, the usage from the pod.
	allocated := loadAllocation(t, provider, "podman", "llm", "vllm-cpu")
	assert.Equal(t, float64(allocated.CPU), resp.CPU.Total)
	assert.Equal(t, int64(allocated.Memory), resp.Memory.TotalBytes)
	assert.Equal(t, 0.5, resp.CPU.Used)
	assert.Equal(t, int64(512<<20), resp.Memory.UsedBytes)
}

func TestGetResources_LocalModelWithoutPodsReportsAllocationOnly(t *testing.T) {
	row := &dbrepo.ModelRow{
		ID:             uuid.New(),
		DeploymentType: catalogconstants.DeploymentTypeLocal,
		ComponentType:  "llm",
		Provider:       "vllm-cpu",
	}

	provider := newProvider(t)
	getter := New(&workertest.Resolver{Runtime: mock.New(runtimeTypes.RuntimeTypePodman)}, provider)
	resp, err := getter.GetResources(t.Context(), row)

	require.NoError(t, err)
	assert.Equal(t, float64(loadAllocation(t, provider, "podman", "llm", "vllm-cpu").CPU), resp.CPU.Total)
	assert.Zero(t, resp.CPU.Used)
	assert.Zero(t, resp.Memory.UsedBytes)
}

func TestGetResources_WorkerUnreachable(t *testing.T) {
	row := &dbrepo.ModelRow{
		ID:             uuid.New(),
		DeploymentType: catalogconstants.DeploymentTypeLocal,
		ComponentType:  "llm",
		Provider:       "vllm-spyre",
		WorkerName:     "lpar-1",
	}

	getter := New(&workertest.Resolver{Err: errors.New("connection refused")}, newProvider(t))
	_, err := getter.GetResources(t.Context(), row)

	require.Error(t, err)

	var valErr *validators.ValidationError
	require.True(t, errors.As(err, &valErr))
	assert.Equal(t, 422, valErr.Code)
}
