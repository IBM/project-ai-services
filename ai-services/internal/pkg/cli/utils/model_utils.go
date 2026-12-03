package utils

import (
	"context"
	"fmt"
	"strings"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
)

// FetchModels retrieves either all models matching the filters or a specific model by name.
// If name is empty, all models matching filters are fetched. Otherwise, the model with that exact name is returned.
func FetchModels(ctx context.Context, modelClient *catalogClient.ModelClient, name string, filters catalogClient.ListModelsParams) ([]catalogClient.Model, error) {
	if name != "" {
		item, err := GetModelByName(ctx, modelClient, name)
		if err != nil {
			return nil, err
		}

		return []catalogClient.Model{*item}, nil
	}

	items, err := modelClient.ListModels(ctx, &filters)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch models: %w", err)
	}

	return items, nil
}

// GetModelByName resolves a model name to its list entry. The server search is a substring
// match, so the results are scanned for a case-insensitive exact match on the name.
func GetModelByName(ctx context.Context, modelClient *catalogClient.ModelClient, name string) (*catalogClient.Model, error) {
	items, err := modelClient.ListModels(ctx, &catalogClient.ListModelsParams{Search: name})
	if err != nil {
		return nil, err
	}

	for i := range items {
		if strings.EqualFold(items[i].Name, name) {
			return &items[i], nil
		}
	}

	return nil, fmt.Errorf("model with name '%s' not found", name)
}
