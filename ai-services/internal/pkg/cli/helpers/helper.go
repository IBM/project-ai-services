package helpers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/accelerator/amdgpu"
	"github.com/project-ai-services/ai-services/internal/pkg/accelerator/spyre"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

const (
	defaultInspectPollInterval = 10 * time.Second
)

// WaitForContainerReadiness polls container health until a conclusive result is
// available, the context is cancelled, or the hard deadline expires.
//
// Podman health states and how each is handled:
//
//   - ""          : no healthcheck configured → success (nothing to wait for).
//   - "healthy"   : probe passed → success.
//   - "unhealthy" : probe ran and failed (failureThreshold exhausted, or
//     HealthcheckOnFailureAction triggered) → fail immediately, no retry.
//   - "starting"  : no conclusive result yet — this covers both the
//     initialDelaySeconds window before the first probe runs AND any period
//     where the container has restarted (resetting health state back to
//     "starting") and is waiting for the next probe cycle. Keep polling
//     until the hard deadline is hit.
//
// pollInterval controls how often InspectContainer is called; pass 0 to use the default (10 s).
func WaitForContainerReadiness(ctx context.Context, runtime runtime.Runtime, containerNameOrId string, timeout time.Duration, pollInterval time.Duration) error {
	var containerStatus *types.Container
	var err error

	if pollInterval <= 0 {
		pollInterval = defaultInspectPollInterval
	}

	// Single hard deadline covering all states, including "starting".
	// This prevents the loop from hanging indefinitely if a container never
	// leaves the starting/restarting cycle.
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(pollInterval)
	defer timer.Stop()

	for {
		containerStatus, err = runtime.InspectContainer(ctx, containerNameOrId)
		if err != nil {
			return fmt.Errorf("failed to check container status: %w", err)
		}

		switch containerStatus.Health {
		case "":
			// No healthcheck configured — consider the container ready.
			return nil
		case string(constants.Ready):
			return nil
		case string(constants.NotReady):
			// A conclusive probe failure — no point waiting further.
			return fmt.Errorf("container health check failed (status: %s)", containerStatus.Health)
		}

		// "starting": no conclusive result yet. Apply the hard deadline so we
		// cannot loop forever, then wait for the next probe cycle.
		if time.Now().After(deadline) {
			return fmt.Errorf("operation timed out waiting for container readiness")
		}

		timer.Reset(pollInterval)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// WaitForContainersCreation waits until all the containers in the provided podID are created within the specified timeout.
func WaitForContainersCreation(ctx context.Context, runtime runtime.Runtime, podID string, expectedContainerCount int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(defaultInspectPollInterval)
	defer timer.Stop()

	for {
		// fetch the pod info
		pInfo, err := runtime.InspectPod(ctx, podID)
		if err != nil {
			return fmt.Errorf("failed to do pod inspect for podID: %s with error: %w", podID, err)
		}

		// if the expected count is reached, then all the containers are created
		// Note: Adding +1 to the expectedContainerCount as there is an additional 'infra' container added to all pods by podman
		if len(pInfo.Containers) == expectedContainerCount+1 {
			return nil
		}

		// if deadline exceeds, stop the container creation check
		if time.Now().After(deadline) {
			return fmt.Errorf("operation timed out waiting for container creation")
		}

		// wait for next poll interval, but respect context cancellation
		timer.Reset(defaultInspectPollInterval)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// ListSpyreCards lists all Spyre cards attached to the system.
// This is a wrapper around spyre.ListCards for backward compatibility.
func ListSpyreCards(ctx context.Context) ([]string, error) {
	return spyre.ListCards(ctx)
}

// FindFreeSpyreCards finds available (free) Spyre cards.
// This is a wrapper around spyre.FindFreeCards for backward compatibility.
func FindFreeSpyreCards(ctx context.Context) ([]string, error) {
	return spyre.FindFreeCards(ctx)
}

// FindFreeAMDGPUDevices returns ROCm device ordinals of idle AMD GPUs.
// It uses sysfs (/sys/class/drm) to determine occupancy — a GPU is free when mem_info_vram_used is at or
// below the idle threshold (a few MiB of driver-reserved VRAM is tolerated), see amdgpu.FindFreeDevices.
func FindFreeAMDGPUDevices(ctx context.Context) ([]string, error) {
	return amdgpu.FindFreeDevices(ctx)
}

func ParseSkipChecks(skipChecks []string) map[string]bool {
	skipMap := make(map[string]bool)
	for _, check := range skipChecks {
		parts := strings.Split(check, ",")
		for _, part := range parts {
			trimmed := strings.TrimSpace(strings.ToLower(part))
			if trimmed != "" {
				skipMap[trimmed] = true
			}
		}
	}

	return skipMap
}

// CheckExistingResourcesForApplication checks if there are resources already existing for the given application name.
func CheckExistingResourcesForApplication(ctx context.Context, runtime runtime.Runtime, appName string, secretNames []string) ([]string, error) {
	// check existing pods for the application
	podsToSkip, err := existingRunningPods(ctx, runtime, fmt.Sprintf("%s=%s", constants.ApplicationAnnotationKey, appName))
	if err != nil {
		return nil, fmt.Errorf("failed to check existing pods: %w", err)
	}

	// check existing secrets for the application
	secretsToSkip, err := existingSecrets(ctx, runtime, secretNames)
	if err != nil {
		return nil, fmt.Errorf("failed to check existing secrets: %w", err)
	}

	resourcesToSkip := append(podsToSkip, secretsToSkip...)

	return resourcesToSkip, nil
}

// CheckExistingResourcesForWorker checks if there are resources already existing for the worker,
// querying pods by each of the provided labels and secrets by name.
func CheckExistingResourcesForWorker(ctx context.Context, runtime runtime.Runtime, labels []string, secretNames []string) ([]string, error) {
	var podsToSkip []string

	for _, label := range labels {
		pods, err := existingRunningPods(ctx, runtime, label)
		if err != nil {
			return nil, fmt.Errorf("failed to check existing pods: %w", err)
		}

		podsToSkip = append(podsToSkip, pods...)
	}

	// check existing secrets for the worker
	secretsToSkip, err := existingSecrets(ctx, runtime, secretNames)
	if err != nil {
		return nil, fmt.Errorf("failed to check existing secrets: %w", err)
	}

	resourcesToSkip := append(podsToSkip, secretsToSkip...)

	return resourcesToSkip, nil
}

// existingRunningPods lists pods matching the given label selector. Any pod that is not in
// Running state is deleted so that the deployment layer can recreate it cleanly.
// Only Running pod names are returned for the skip list.
func existingRunningPods(ctx context.Context, runtime runtime.Runtime, label string) ([]string, error) {
	//nolint:prealloc // as capacity is unknown and depends on runtime.ListPods response
	var podsToSkip []string
	pods, err := runtime.ListPods(ctx, map[string][]string{
		"label": {label},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}

	if len(pods) == 0 {
		// No existing pods found for application
		return nil, nil
	}

	logger.InfolnCtx(ctx, "Checking status of existing pods...")
	for _, pod := range pods {
		logger.InfofCtx(ctx, "Existing pod found: %s with status: %s\n", pod.Name, pod.Status)
		if pod.Status != "Running" {
			logger.WarningfCtx(ctx, "Pod %q is in %q state — deleting it so it can be redeployed\n", pod.Name, pod.Status)

			if err := runtime.DeletePod(ctx, pod.ID, utils.BoolPtr(true)); err != nil {
				return nil, fmt.Errorf("failed to delete non-running pod %q: %w", pod.Name, err)
			}

			continue
		}
		podsToSkip = append(podsToSkip, pod.Name)
	}

	return podsToSkip, nil
}

func existingSecrets(ctx context.Context, runtime runtime.Runtime, secretNames []string) ([]string, error) {
	secretsToSkip := make([]string, 0, len(secretNames))
	for _, secretName := range secretNames {
		secret, err := runtime.ListSecrets(ctx, map[string][]string{
			"name": {secretName},
		})
		if err != nil && !strings.Contains(err.Error(), constants.ErrSecretNotFound) {
			return nil, fmt.Errorf("failed to list secrets: %w", err)
		}
		if len(secret) != 0 {
			logger.InfofCtx(ctx, "Existing secret found: %s\n", secret[0])
			secretsToSkip = append(secretsToSkip, secretName)
		}
	}

	return secretsToSkip, nil
}
