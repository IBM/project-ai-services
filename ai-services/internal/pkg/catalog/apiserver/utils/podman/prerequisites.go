package podman

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/cli/helpers"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/image"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	remoteruntime "github.com/project-ai-services/ai-services/internal/pkg/runtime/remote"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/payload"
	workerpb "github.com/project-ai-services/ai-services/internal/pkg/worker/proto"
)

// abortTimeout bounds the best-effort cleanup of download containers.
const abortTimeout = 30 * time.Second

// PullImages pulls only the missing images from the provided list using the given runtime.
// Images that are already present are skipped. It is shared by the application and model
// deployment paths.
func PullImages(ctx context.Context, rt runtime.Runtime, images []string) error {
	if len(images) == 0 {
		return nil
	}

	imgHelper := &image.Images{Runtime: rt}
	if err := imgHelper.IfNotPresent(ctx, images); err != nil {
		return fmt.Errorf("failed to pull images: %w", err)
	}

	return nil
}

// DownloadModels downloads the given models to the models directory of the target host.
//
// For remote workers the download is split into short gRPC commands so no stream
// command is held open for the length of a (possibly very long) download:
//  1. COMMAND_TYPE_DOWNLOAD_MODEL — launches the tools container and returns
//     the container ID immediately.
//  2. COMMAND_TYPE_CHECK_MODEL_DOWNLOAD — reports at once whether the container has
//     exited. The control plane calls it in a loop until every download is done.
//
// For local deployments helpers.DownloadModelContainer is called directly with the
// local models path. It is shared by the application and model deployment paths.
func DownloadModels(ctx context.Context, rt runtime.Runtime, models []string) error {
	if remoteRT, ok := rt.(*remoteruntime.RemoteRuntime); ok {
		return downloadModelsRemote(ctx, remoteRT, models)
	}

	modelsPath := utils.GetModelsPath()

	for _, modelName := range models {
		logger.InfofCtx(ctx, "Downloading model: %s\n", modelName)

		if err := helpers.DownloadModelContainer(ctx, modelName, modelsPath); err != nil {
			return fmt.Errorf("failed to download model %s: %w", modelName, err)
		}
	}

	return nil
}

// downloadModelsRemote starts all model download containers on the remote worker, then polls
// them from the control plane until every download has finished. Each command returns
// immediately, so no worker stream command is held open while a model downloads.
//
// If a download fails, the timeout passes, or ctx is cancelled (e.g. the deployment is
// deleted), the containers that are still running are removed on the worker.
func downloadModelsRemote(ctx context.Context, rt *remoteruntime.RemoteRuntime, models []string) error {
	pending := make(map[string]string, len(models)) // container ID -> model name

	err := startModelDownloads(ctx, rt, models, pending)
	if err == nil {
		err = pollModelDownloads(ctx, rt, pending)
	}

	if err != nil {
		abortModelDownloads(rt, pending)
	}

	return err
}

// startModelDownloads starts one download container per model and records its ID in pending.
func startModelDownloads(ctx context.Context, rt *remoteruntime.RemoteRuntime, models []string, pending map[string]string) error {
	for _, modelName := range models {
		logger.InfofCtx(ctx, "Downloading model: %s\n", modelName)

		res, err := rt.Send(ctx, workerpb.CommandType_COMMAND_TYPE_DOWNLOAD_MODEL, payload.DownloadModel{
			Model: modelName,
		})
		if err != nil {
			return fmt.Errorf("failed to start model download %s: %w", modelName, err)
		}

		var containerID string
		if err := json.Unmarshal(res.GetData(), &containerID); err != nil {
			return fmt.Errorf("failed to decode container ID for model %s: %w", modelName, err)
		}

		pending[containerID] = modelName
	}

	return nil
}

// pollModelDownloads checks every pending download each poll interval and removes it from
// pending once it has finished. It gives up when ModelDownloadTimeout passes or ctx is done,
// leaving the unfinished downloads in pending for the caller to abort.
func pollModelDownloads(ctx context.Context, rt *remoteruntime.RemoteRuntime, pending map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, constants.ModelDownloadTimeout)
	defer cancel()

	ticker := time.NewTicker(constants.ModelDownloadPollInterval)
	defer ticker.Stop()

	for len(pending) > 0 {
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for model downloads: %w", ctx.Err())
		case <-ticker.C:
		}

		for containerID, modelName := range pending {
			done, err := checkModelDownload(ctx, rt, containerID)
			if err != nil {
				return fmt.Errorf("model download failed for %s: %w", modelName, err)
			}

			if done {
				delete(pending, containerID)
			}
		}
	}

	return nil
}

// checkModelDownload asks the worker whether the download container has exited.
func checkModelDownload(ctx context.Context, rt *remoteruntime.RemoteRuntime, containerID string) (bool, error) {
	res, err := rt.Send(ctx, workerpb.CommandType_COMMAND_TYPE_CHECK_MODEL_DOWNLOAD, payload.CheckModelDownload{
		ContainerID: containerID,
	})
	if err != nil {
		return false, err
	}

	var done bool
	if err := json.Unmarshal(res.GetData(), &done); err != nil {
		return false, fmt.Errorf("failed to decode download status: %w", err)
	}

	return done, nil
}

// abortModelDownloads force-removes the given download containers on the worker. It uses a
// fresh context because the caller's context may already be cancelled, and ignores errors:
// this is best-effort cleanup.
func abortModelDownloads(rt *remoteruntime.RemoteRuntime, pending map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), abortTimeout)
	defer cancel()

	for containerID := range pending {
		_, _ = rt.Send(ctx, workerpb.CommandType_COMMAND_TYPE_CHECK_MODEL_DOWNLOAD, payload.CheckModelDownload{
			ContainerID: containerID,
			Abort:       true,
		})
	}
}
