package resources

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/mock"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeWorkerResolver struct {
	rt  runtime.Runtime
	err error
}

func (f *fakeWorkerResolver) ID(_ string) (uuid.UUID, bool) { return uuid.New(), true }

func (f *fakeWorkerResolver) Info(_ context.Context, _ uuid.UUID) (string, string, error) {
	return "", "", f.err
}

func (f *fakeWorkerResolver) Validate(_ context.Context, _ string) error { return f.err }

func (f *fakeWorkerResolver) RuntimeType(_ context.Context, _ string) (string, error) {
	return "", f.err
}

func (f *fakeWorkerResolver) DomainSuffix(_ string) (string, error) { return ".nip.io", f.err }

func (f *fakeWorkerResolver) PrivateIngressHost(name string) (string, error) {
	return name + ".nip.io", f.err
}

func (f *fakeWorkerResolver) PrivateIngressPort(_ string) string { return "8080" }

func (f *fakeWorkerResolver) NewRuntime(_ context.Context, _, _ string) (runtime.Runtime, error) {
	if f.err != nil {
		return nil, f.err
	}

	return f.rt, nil
}

func newProvider(t *testing.T) *catalog.CatalogProvider {
	t.Helper()

	provider, err := catalog.NewCatalogProvider(nil)
	require.NoError(t, err)

	return provider
}

func TestGetResources_RemoteModelReportsZeros(t *testing.T) {
	row := &dbrepo.ModelRow{
		ID:             uuid.New(),
		DeploymentType: catalogconstants.DeploymentTypeRemote,
		ComponentType:  "llm",
		Provider:       "watsonx",
	}

	getter := New(&fakeWorkerResolver{err: errors.New("must not be contacted")}, newProvider(t))
	resp, err := getter.GetResources(context.Background(), row)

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
	_, err := mockRT.CreatePod(context.Background(), strings.NewReader(podManifest), nil)
	require.NoError(t, err)

	row := &dbrepo.ModelRow{
		ID:                modelID,
		DeploymentType:    catalogconstants.DeploymentTypeLocal,
		ComponentType:     "llm",
		Provider:          "vllm-cpu",
		WorkerName:        "Local",
		WorkerRuntimeType: "podman",
	}

	getter := New(&fakeWorkerResolver{rt: mockRT}, newProvider(t))
	resp, err := getter.GetResources(context.Background(), row)

	require.NoError(t, err)
	// The allocation comes from the provider's podman metadata.yaml, the usage from the pod.
	assert.Equal(t, 10.0, resp.CPU.Total)
	assert.Equal(t, int64(161061273600), resp.Memory.TotalBytes)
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

	getter := New(&fakeWorkerResolver{rt: mock.New(runtimeTypes.RuntimeTypePodman)}, newProvider(t))
	resp, err := getter.GetResources(context.Background(), row)

	require.NoError(t, err)
	assert.Equal(t, 10.0, resp.CPU.Total)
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

	getter := New(&fakeWorkerResolver{err: errors.New("connection refused")}, newProvider(t))
	_, err := getter.GetResources(context.Background(), row)

	require.Error(t, err)

	var valErr *validators.ValidationError
	require.True(t, errors.As(err, &valErr))
	assert.Equal(t, 422, valErr.Code)
}
