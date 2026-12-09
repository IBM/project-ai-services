package applicationservice

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/mock"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workersByID is a worker.Resolver with one runtime per worker. It records the namespace each
// runtime was requested with.
type workersByID struct {
	names      map[uuid.UUID]string
	runtimes   map[string]runtime.Runtime
	namespaces map[string]string
}

func (w *workersByID) ID(_ string) (uuid.UUID, bool) { return uuid.Nil, false }

func (w *workersByID) Info(_ context.Context, id uuid.UUID) (string, string, error) {
	name, ok := w.names[id]
	if !ok {
		return "", "", fmt.Errorf("unknown worker %s", id)
	}

	return name, string(w.runtimes[name].Type()), nil
}

func (w *workersByID) Validate(_ context.Context, _ string) error { return nil }

func (w *workersByID) RuntimeType(_ context.Context, name string) (string, error) {
	return string(w.runtimes[name].Type()), nil
}

func (w *workersByID) DomainSuffix(_ string) (string, error) { return "", nil }

func (w *workersByID) PrivateIngressHost(name string) (string, error) { return name, nil }

func (w *workersByID) PrivateIngressPort(_ string) string { return "" }

func (w *workersByID) NewRuntime(_ context.Context, name, namespace string) (runtime.Runtime, error) {
	w.namespaces[name] = namespace

	return w.runtimes[name], nil
}

// addPod creates a pod labelled with id on rt, which is how the resources lookup finds it.
func addPod(t *testing.T, rt runtime.Runtime, name string, id uuid.UUID) {
	t.Helper()

	manifest := `
apiVersion: v1
kind: Pod
metadata:
  name: ` + name + `
  labels:
    ` + constants.ApplicationTemplateKey + `: ` + id.String() + `
spec:
  containers:
  - name: c
    image: img:latest
`
	_, err := rt.CreatePod(t.Context(), strings.NewReader(manifest), nil)
	require.NoError(t, err)
}

// A model shared by an application can run on another worker than the application. Its usage is
// then only visible through the model's own worker.
func TestProcessComponentResources_ModelOnAnotherWorker(t *testing.T) {
	provider, err := catalog.NewCatalogProvider(nil)
	require.NoError(t, err)

	appWorker, modelWorker := uuid.New(), uuid.New()
	appRT := mock.New(runtimeTypes.RuntimeTypePodman)
	modelRT := mock.New(runtimeTypes.RuntimeTypePodman)
	workers := &workersByID{
		names:      map[uuid.UUID]string{appWorker: "app-worker", modelWorker: "model-worker"},
		runtimes:   map[string]runtime.Runtime{"app-worker": appRT, "model-worker": modelRT},
		namespaces: map[string]string{},
	}

	modelID, storeID := uuid.New(), uuid.New()
	addPod(t, modelRT, "llm-pod", modelID)
	addPod(t, appRT, "store-pod", storeID)

	components := &componentsByID{components: map[uuid.UUID]*models.Component{
		modelID: {ID: modelID, Type: "llm", Provider: "vllm-cpu", WorkerID: &modelWorker},
		storeID: {ID: storeID, Type: "vector_store", Provider: "opensearch", WorkerID: &appWorker},
	}}
	s := &ApplicationServiceBase{ComponentRepo: components, Workers: workers}

	t.Run("a model is read through its own worker and the models namespace", func(t *testing.T) {
		totals := catalogutils.NewResourceTotals()

		require.NoError(t, s.processComponentResources(t.Context(), modelID, provider, appRT, totals))

		resp := totals.Response()
		assert.Equal(t, 0.5, resp.CPU.Used, "the pod runs on the model's worker, not the application's")
		assert.Equal(t, int64(512<<20), resp.Memory.UsedBytes)
		assert.Equal(t, 10.0, resp.CPU.Total, "the allocation of vllm-cpu")
		assert.Equal(t, catalogutils.ModelsNamespace(), workers.namespaces["model-worker"])
	})

	t.Run("another component stays on the application's runtime", func(t *testing.T) {
		workers.namespaces = map[string]string{}
		totals := catalogutils.NewResourceTotals()

		require.NoError(t, s.processComponentResources(t.Context(), storeID, provider, appRT, totals))

		resp := totals.Response()
		assert.Equal(t, 0.5, resp.CPU.Used)
		assert.Equal(t, 2.0, resp.CPU.Total, "the allocation of opensearch")
		assert.Empty(t, workers.namespaces, "no other runtime is created for it")
	})

	t.Run("a model whose worker is gone fails", func(t *testing.T) {
		gone := uuid.New()
		orphan := uuid.New()
		components.components[orphan] = &models.Component{ID: orphan, Type: "llm", Provider: "vllm-cpu", WorkerID: &gone}

		err := s.processComponentResources(t.Context(), orphan, provider, appRT, catalogutils.NewResourceTotals())

		require.ErrorContains(t, err, "failed to resolve worker of model")
	})
}
