package utils

import (
	"context"
	"fmt"
	"math"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	clitemplates "github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	consts "github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
)

// ResourceTotals aggregates the allocated and used CPU, memory and accelerator cards of the pods
// of one or more catalog resources (services, components, models). It is shared by every resources
// API so they all report usage the same way.
type ResourceTotals struct {
	allocatedCPU    int
	allocatedMemory int
	usedCPU         float64
	usedMemory      uint64
	spyreCards      map[string]bool
}

// NewResourceTotals returns an empty ResourceTotals.
func NewResourceTotals() *ResourceTotals {
	return &ResourceTotals{spyreCards: make(map[string]bool)}
}

// AddAllocated adds the resources a catalog item reserves, as declared in its runtime metadata.
func (t *ResourceTotals) AddAllocated(runtimeMetadata *clitemplates.AppMetadata) {
	if runtimeMetadata.Resources != nil {
		t.allocatedCPU += runtimeMetadata.Resources.CPU
		t.allocatedMemory += runtimeMetadata.Resources.Memory
	}
}

// AddComponent adds one component (a model, a vector store, ...): its allocation, read from the
// provider's runtime metadata for the runtime type of rt, and the usage of the pods labelled with
// its ID that run on rt. rt must therefore be the runtime of the worker the component runs on.
func (t *ResourceTotals) AddComponent(
	ctx context.Context,
	rt runtime.Runtime,
	catalogProvider *catalog.CatalogProvider,
	componentType, providerID, componentID string,
) error {
	scopedProvider, err := catalogProvider.WithRuntime(rt.Type().String())
	if err != nil {
		return fmt.Errorf("failed to scope catalog provider for runtime %q: %w", rt.Type().String(), err)
	}

	runtimeMetadata, err := scopedProvider.LoadComponentRuntimeMetadata(componentType, providerID)
	if err != nil {
		return fmt.Errorf("failed to load runtime metadata for component %s/%s: %w", componentType, providerID, err)
	}

	t.AddAllocated(runtimeMetadata)

	if err := t.AddUsedByTemplateID(ctx, rt, componentID); err != nil {
		return fmt.Errorf("failed to get used resources for component %s: %w", componentID, err)
	}

	return nil
}

// AddUsedByTemplateID adds the live usage of every pod labelled with the given catalog resource ID.
func (t *ResourceTotals) AddUsedByTemplateID(ctx context.Context, rt runtime.Runtime, templateID string) error {
	filters := map[string][]string{
		"label": {fmt.Sprintf("%s=%s", consts.ApplicationTemplateKey, templateID)},
	}

	pods, err := rt.ListPods(ctx, filters)
	if err != nil {
		return fmt.Errorf("failed to list pods for template %s: %w", templateID, err)
	}

	for _, pod := range pods {
		if err := t.addPodUsage(ctx, rt, pod.Name); err != nil {
			return fmt.Errorf("failed to get used resources for pod %s: %w", pod.Name, err)
		}
	}

	return nil
}

func (t *ResourceTotals) addPodUsage(ctx context.Context, rt runtime.Runtime, podName string) error {
	resources, err := rt.GetPodResources(ctx, podName)
	if err != nil {
		return fmt.Errorf("failed to get resources for pod %s: %w", podName, err)
	}

	for _, card := range resources.SpyreCards {
		t.spyreCards[card] = true
	}

	t.usedCPU += resources.CPU
	t.usedMemory += resources.MemUsage

	return nil
}

// Response builds the API response from the aggregated totals.
func (t *ResourceTotals) Response() *types.ApplicationResourcesResponse {
	totalSpyreCards := make([]string, 0, len(t.spyreCards))
	for card := range t.spyreCards {
		totalSpyreCards = append(totalSpyreCards, card)
	}

	accelerators := make(map[string][]string)
	if len(totalSpyreCards) > 0 {
		accelerators[consts.SpyreResourceName] = totalSpyreCards
	}

	return &types.ApplicationResourcesResponse{
		CPU: types.ApplicationCPUInfo{
			Total: float64(t.allocatedCPU),
			Used:  math.Round(t.usedCPU*consts.PercentageDivisor) / consts.PercentageDivisor,
		},
		Memory: types.ApplicationMemInfo{
			TotalBytes: int64(t.allocatedMemory),
			UsedBytes:  int64(t.usedMemory),
		},
		Accelerators: accelerators,
	}
}
