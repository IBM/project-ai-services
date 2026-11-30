package utils

import (
	"context"
	"fmt"
	"strings"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
)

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
