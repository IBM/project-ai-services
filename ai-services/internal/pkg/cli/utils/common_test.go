package utils

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

// setDeletionPolling overrides the polling settings for the duration of a test.
func setDeletionPolling(t *testing.T, interval time.Duration, attempts int) {
	t.Helper()

	origInterval, origAttempts := deletionPollInterval, deletionMaxAttempts
	deletionPollInterval, deletionMaxAttempts = interval, attempts
	t.Cleanup(func() { deletionPollInterval, deletionMaxAttempts = origInterval, origAttempts })
}

func TestWaitForDeletion_NotFoundAfterPolling(t *testing.T) {
	setDeletionPolling(t, time.Millisecond, 5)

	calls := 0
	fetch := func(context.Context) error {
		calls++
		if calls < 3 {
			return nil
		}

		return &catalogClient.HTTPError{StatusCode: http.StatusNotFound}
	}

	err := WaitForDeletion(context.Background(), "Model", fetch)

	require.NoError(t, err)
	assert.Equal(t, 3, calls)
}

func TestWaitForDeletion_Timeout(t *testing.T) {
	setDeletionPolling(t, time.Millisecond, 2)

	err := WaitForDeletion(context.Background(), "Model", func(context.Context) error { return nil })

	assert.ErrorContains(t, err, "timeout waiting for model deletion")
}

func TestWaitForDeletion_FetchError(t *testing.T) {
	setDeletionPolling(t, time.Millisecond, 2)

	fetch := func(context.Context) error {
		return &catalogClient.HTTPError{StatusCode: http.StatusInternalServerError}
	}

	err := WaitForDeletion(context.Background(), "Application", fetch)

	var httpErr *catalogClient.HTTPError
	require.True(t, errors.As(err, &httpErr))
	assert.ErrorContains(t, err, "failed to fetch application")
}

func TestWaitForDeletion_ContextCancelled(t *testing.T) {
	setDeletionPolling(t, time.Hour, 2)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := WaitForDeletion(ctx, "Model", func(context.Context) error { return nil })

	assert.ErrorIs(t, err, context.Canceled)
}

func TestPollUntil_DoneAfterPolling(t *testing.T) {
	calls := 0
	opts := PollOptions{Interval: time.Millisecond, Timeout: time.Second, Name: "thing"}

	err := PollUntil(context.Background(), opts, func(context.Context) (bool, error) {
		calls++

		return calls == 3, nil
	})

	require.NoError(t, err)
	assert.Equal(t, 3, calls)
}

func TestPollUntil_CheckError(t *testing.T) {
	sentinel := errors.New("boom")
	opts := PollOptions{Interval: time.Millisecond, Timeout: time.Second, Name: "thing"}

	err := PollUntil(context.Background(), opts, func(context.Context) (bool, error) {
		return false, sentinel
	})

	assert.ErrorIs(t, err, sentinel)
}

func TestPollUntil_Timeout(t *testing.T) {
	opts := PollOptions{Interval: time.Millisecond, Timeout: 20 * time.Millisecond, Name: "model 'm'"}

	err := PollUntil(context.Background(), opts, func(context.Context) (bool, error) {
		return false, nil
	})

	assert.EqualError(t, err, "timeout waiting for model 'm' to be ready")
}

func TestPollUntil_ContextCancelled(t *testing.T) {
	opts := PollOptions{Interval: time.Hour, Timeout: time.Hour, Name: "thing"}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := PollUntil(ctx, opts, func(context.Context) (bool, error) { return false, nil })

	assert.ErrorIs(t, err, context.Canceled)
}

func TestPSTableHeaders(t *testing.T) {
	t.Run("normal output", func(t *testing.T) {
		assert.Equal(t,
			[]string{"MODEL NAME", "WORKER", "RUNTIME", "NAMESPACE", "POD NAME", "STATUS"},
			psTableHeaders("MODEL NAME", false))
	})

	t.Run("wide output", func(t *testing.T) {
		assert.Equal(t,
			[]string{"APPLICATION NAME", "WORKER", "RUNTIME", "NAMESPACE", "POD ID", "POD NAME", "STATUS", "CREATED", "CONTAINERS"},
			psTableHeaders("APPLICATION NAME", true))
	})
}

// The collapse indices passed to the printer must point at the resource, worker and runtime
// columns, both in the headers and in the rows produced by BuildPSRows.
func TestPSCollapseColumnsMatchLayout(t *testing.T) {
	pod := catalogTypes.Pod{PodID: "1234567890abcdef", PodName: "my-pod", Status: catalogTypes.Running}

	for _, wide := range []bool{false, true} {
		headers := psTableHeaders("RESOURCE", wide)
		rows := BuildPSRows("my-res", "lpar-1", "ns", "podman", "", []catalogTypes.Pod{pod}, wide)
		require.Len(t, rows, 1)

		assert.Len(t, rows[0], len(headers), "wide=%v", wide)

		assert.Equal(t, "RESOURCE", headers[PSColResourceName])
		assert.Equal(t, "WORKER", headers[PSColWorker])
		assert.Equal(t, "RUNTIME", headers[PSColRuntime])

		assert.Equal(t, "my-res", rows[0][PSColResourceName])
		assert.Equal(t, "lpar-1", rows[0][PSColWorker])
		assert.Equal(t, "podman", rows[0][PSColRuntime])
	}
}

func TestBuildEmptyPSRow(t *testing.T) {
	t.Run("normal output", func(t *testing.T) {
		row := BuildEmptyPSRow("granite", "", "", "", "offline", false)
		assert.Equal(t, []string{"granite", "-", "-", "-", "-", "offline"}, row)
	})

	t.Run("wide output", func(t *testing.T) {
		row := BuildEmptyPSRow("granite", "lpar-1", "ns", "podman", "connected", true)
		assert.Equal(t, []string{"granite", "lpar-1", "podman", "ns", "-", "-", "connected", "-", "-"}, row)
	})
}

func TestBuildPSRows(t *testing.T) {
	t.Run("empty pods", func(t *testing.T) {
		rows := BuildPSRows("my-app", "lpar-1", "", "podman", "running", nil, false)
		assert.Equal(t, [][]string{{"my-app", "lpar-1", "podman", "-", "-", "running"}}, rows)
	})

	t.Run("with pods", func(t *testing.T) {
		pods := []catalogTypes.Pod{
			{PodID: "1234567890abcdef", PodName: "my-pod", Status: catalogTypes.Running, Healthy: true},
		}
		rows := BuildPSRows("my-app", "lpar-1", "default", "podman", "", pods, false)
		assert.Equal(t, [][]string{{"my-app", "lpar-1", "podman", "default", "my-pod", "running (healthy)"}}, rows)
	})

	t.Run("pod with empty namespace and podman runtime uses dash", func(t *testing.T) {
		pods := []catalogTypes.Pod{
			{PodID: "ab19e25abb123456", PodName: "llm-ab19e25abb", Status: catalogTypes.Running, Healthy: false},
		}
		rows := BuildPSRows("test-cpu", "Local", "", "podman", "", pods, false)
		assert.Equal(t, [][]string{{"test-cpu", "Local", "podman", "-", "llm-ab19e25abb", "running (unhealthy)"}}, rows)
	})
}

func TestWithInstanceName(t *testing.T) {
	t.Run("normal output", func(t *testing.T) {
		row := BuildPodRowFromAPI("my-app", "Local", "ns", "podman", catalogTypes.Pod{PodName: "opensearch-0", Status: catalogTypes.Running, Healthy: true}, false)

		assert.Equal(t,
			[]string{"my-app", "Local", "podman", "ns", "opensearch-0", "my-app-ab12cd34", "running (healthy)"},
			WithInstanceName(row, "my-app-ab12cd34", false))
	})

	t.Run("wide output", func(t *testing.T) {
		row := BuildPodRowFromAPI("my-app", "Local", "ns", "podman", catalogTypes.Pod{PodID: "1234567890abcdef", PodName: "opensearch-0", Status: catalogTypes.Running, Healthy: true}, true)

		assert.Equal(t,
			[]string{"my-app", "Local", "podman", "ns", "1234567890ab", "opensearch-0", "my-app-ab12cd34", "running (healthy)", "-", "-"},
			WithInstanceName(row, "my-app-ab12cd34", true))
	})

	t.Run("placeholder row", func(t *testing.T) {
		assert.Equal(t,
			[]string{"my-app", "-", "-", "-", "-", "-", "-"},
			WithInstanceName(BuildEmptyPSRow("my-app", "", "", "", "", false), "-", false))
	})

	// A remote model (watsonx, remote vLLM) has no pod, worker, runtime or namespace.
	t.Run("remote model", func(t *testing.T) {
		pod := catalogTypes.Pod{Status: "connected"}

		assert.Equal(t,
			[]string{"my-app", "-", "-", "-", "-", "prod-watsonx", "connected"},
			WithInstanceName(BuildPodRowFromAPI("my-app", "", "", "", pod, false), "prod-watsonx", false))
		assert.Equal(t,
			[]string{"my-app", "-", "-", "-", "-", "-", "prod-watsonx", "connected", "-", "-"},
			WithInstanceName(BuildPodRowFromAPI("my-app", "", "", "", pod, true), "prod-watsonx", true))
	})
}

// INSTANCE NAME sits right after POD NAME, so a row from WithInstanceName lines up with the header.
func TestApplicationPSRowMatchesHeader(t *testing.T) {
	for _, wide := range []bool{false, true} {
		header := WithInstanceName(psTableHeaders("APPLICATION NAME", wide), "INSTANCE NAME", wide)
		row := WithInstanceName(BuildPodRowFromAPI("my-app", "Local", "ns", "podman", catalogTypes.Pod{PodName: "p"}, wide), "inst", wide)

		require.Len(t, row, len(header), "wide=%v", wide)

		podName := slices.Index(header, "POD NAME")
		assert.Equal(t, "INSTANCE NAME", header[podName+1])
		assert.Equal(t, "p", row[podName])
		assert.Equal(t, "inst", row[podName+1])
	}
}
