package model

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

func TestBuildModelPSRows_LocalWithPods(t *testing.T) {
	ps := &models.ModelPSResponse{
		Name:        "granite-llm",
		Status:      "Running",
		WorkerName:  "lpar-1",
		RuntimeType: "podman",
		Pods: []types.Pod{
			{PodID: "abcdef1234567890", PodName: "vllm-pod", Status: types.Running, Healthy: true},
			{PodID: "1234567890abcdef", PodName: "vllm-pod-2", Status: types.Exited},
		},
	}

	rows := buildModelPSRows(ps, false)

	assert.Equal(t, [][]string{
		{"granite-llm", "lpar-1", "podman", "-", "vllm-pod", "running (healthy)"},
		{"granite-llm", "lpar-1", "podman", "-", "vllm-pod-2", "exited"},
	}, rows)
}

func TestBuildModelPSRows_LocalWide(t *testing.T) {
	ps := &models.ModelPSResponse{
		Name:        "granite-llm",
		WorkerName:  "lpar-1",
		RuntimeType: "podman",
		Pods:        []types.Pod{{PodID: "abcdef1234567890", PodName: "vllm-pod", Status: types.Exited}},
	}

	rows := buildModelPSRows(ps, true)

	assert.Len(t, rows, 1)
	assert.Len(t, rows[0], 9)
	assert.Equal(t, "abcdef123456", rows[0][4])
}

func TestBuildModelPSRows_RemoteNoPods(t *testing.T) {
	ps := &models.ModelPSResponse{
		Name:           "prod-watsonx",
		DeploymentType: "remote",
		Status:         "connected",
		Pods:           []types.Pod{},
	}

	assert.Equal(t,
		[][]string{{"prod-watsonx", "-", "-", "-", "-", "connected"}},
		buildModelPSRows(ps, false),
	)

	wide := buildModelPSRows(ps, true)
	assert.Len(t, wide, 1)
	assert.Len(t, wide[0], 9)
	assert.Equal(t, "connected", wide[0][6])
}

func TestFetchModelPSRows_AggregatesErrors(t *testing.T) {
	items := []catalogClient.Model{{ID: "1", Name: "ok-a"}, {ID: "2", Name: "bad-b"}, {ID: "3", Name: "ok-c"}, {ID: "4", Name: "bad-d"}}
	getPS := func(_ context.Context, id string) (*models.ModelPSResponse, error) {
		if id == "2" || id == "4" {
			return nil, errors.New("worker unreachable")
		}

		return &models.ModelPSResponse{Name: "model-" + id, Status: "Running"}, nil
	}

	rows, err := fetchModelPSRows(context.Background(), items, false, getPS)

	assert.Equal(t, [][]string{
		{"model-1", "-", "-", "-", "-", "Running"},
		{"model-3", "-", "-", "-", "-", "Running"},
	}, rows)
	require.Error(t, err)
	assert.ErrorContains(t, err, "failed to fetch model 'bad-b': worker unreachable")
	assert.ErrorContains(t, err, "failed to fetch model 'bad-d': worker unreachable")
}

func TestFetchModelPSRows_NoErrors(t *testing.T) {
	getPS := func(_ context.Context, _ string) (*models.ModelPSResponse, error) {
		return &models.ModelPSResponse{Name: "m", Status: "connected"}, nil
	}

	rows, err := fetchModelPSRows(context.Background(), []catalogClient.Model{{ID: "1", Name: "m"}}, false, getPS)

	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

func TestPsOptions_Wide(t *testing.T) {
	assert.True(t, psOptions{output: "WIDE"}.wide())
	assert.False(t, psOptions{}.wide())
}
