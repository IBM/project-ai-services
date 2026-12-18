package helpers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	spec "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/project-ai-services/ai-services/assets"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/models"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/podman"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	"go.podman.io/podman/v6/pkg/specgen"
)

func ListModels(template, appName string) ([]string, error) {
	tp := templates.NewEmbedTemplateProvider(&assets.ApplicationFS)
	tmpls, err := tp.LoadAllTemplates(template)
	if err != nil {
		return nil, fmt.Errorf("error loading templates for %s: %w", template, err)
	}

	models := func(podSpec models.PodSpec) []string {
		modelAnnotations := []string{}
		for key, value := range podSpec.Annotations {
			if strings.HasPrefix(key, constants.ModelAnnotationKey) {
				modelAnnotations = append(modelAnnotations, value)
			}
		}

		return modelAnnotations
	}

	modelList := []string{}
	for _, tmpl := range tmpls {
		ps, err := tp.LoadPodTemplateWithValues(template, tmpl.Name(), appName, nil, nil)
		if err != nil {
			return nil, fmt.Errorf("error loading pod template: %w", err)
		}
		modelList = append(modelList, models(*ps)...)
	}

	return modelList, nil
}

func DownloadModel(ctx context.Context, model, targetDir string) error {
	// check for target model directory
	fileInfo, err := os.Stat(targetDir)
	if err != nil {
		return fmt.Errorf("cannot access directory: %s, err: %w", targetDir, err)
	}

	// verify it's a directory
	if !fileInfo.IsDir() {
		return fmt.Errorf("path is not a directory: %s", targetDir)
	}

	// check if user has write permissions to the directory
	// try to create a temporary file to verify write access
	testFile := targetDir + "/.write_test"
	f, err := os.Create(testFile)
	if err != nil {
		return fmt.Errorf("user does not have write permission to directory: %s, err: %w", targetDir, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("failed to close test file: %w", err)
	}
	if err := os.Remove(testFile); err != nil {
		return fmt.Errorf("failed to remove test file: %w", err)
	}

	return DownloadModelContainer(ctx, model, targetDir)
}

// StartModelDownloadContainer launches the tools container that downloads model
// and returns the container ID immediately without waiting for the download to
// finish. The caller is responsible for checking completion via PollModelDownload
// or WaitForModelDownload.
func StartModelDownloadContainer(ctx context.Context, model, targetDir string) (string, error) {
	absTargetDir, err := filepath.Abs(targetDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve absolute path for %s: %w", targetDir, err)
	}

	logger.InfofCtx(ctx, "Downloading model %s to %s\n", model, targetDir)

	// Get Podman client
	runtimeClient, err := podman.NewPodmanClient()
	if err != nil {
		return "", fmt.Errorf("failed to create podman client: %w", err)
	}

	// Create container spec
	s := specgen.NewSpecGenerator(vars.ToolImage, false)
	terminal := true
	stdin := true
	s.Terminal = &terminal
	s.Stdin = &stdin
	// No offline retry: when the Hub is unreachable hf already reuses a non-empty local_dir itself
	// (air-gapped hosts keep working), and any other failure, for example a full disk, must fail
	// the download instead of being retried offline.
	s.Command = []string{"hf", "download", model, "--local-dir", "/models/" + model}
	// The Xet transfer backend buffers large chunks in memory, which can get the container OOM
	// killed (exit 137) on multi-GB models. When the user opts out, the plain HTTP path streams
	// to disk instead.
	if vars.DisableXet {
		s.Env = map[string]string{"HF_HUB_DISABLE_XET": "1"}
	}
	// Not auto-removed: the completion check must read the exit code first, then removes
	// the container itself. With Remove=true the container vanishes on exit and a failed
	// download would be indistinguishable from a successful one.

	// Convert mounts
	s.Mounts = []spec.Mount{
		{
			Type:        "bind",
			Source:      absTargetDir,
			Destination: "/models",
			Options:     []string{"z"},
		},
	}

	containerID, err := runtimeClient.StartContainerWithSpec(ctx, s)
	if err != nil {
		return "", fmt.Errorf("failed to start model download container: %w", err)
	}

	return containerID, nil
}

// PollModelDownload checks the download container once and returns immediately.
// done is false while the download is still running. When the container has exited it is
// removed, and the error is non-nil if the download failed.
func PollModelDownload(containerID string) (bool, error) {
	runtimeClient, err := podman.NewPodmanClient()
	if err != nil {
		return false, fmt.Errorf("failed to create podman client: %w", err)
	}

	return runtimeClient.CheckContainerExit(containerID)
}

// AbortModelDownload force-removes the download container, which stops it.
func AbortModelDownload(containerID string) error {
	runtimeClient, err := podman.NewPodmanClient()
	if err != nil {
		return fmt.Errorf("failed to create podman client: %w", err)
	}

	return runtimeClient.RemoveContainer(containerID)
}

// WaitForModelDownload waits for the download container identified by containerID to exit
// (bounded by constants.ModelDownloadTimeout) and returns an error if the download failed.
// It respects ctx cancellation so it integrates cleanly with deployment timeouts.
func WaitForModelDownload(ctx context.Context, containerID string) error {
	runtimeClient, err := podman.NewPodmanClient()
	if err != nil {
		return fmt.Errorf("failed to create podman client: %w", err)
	}

	ctx, stop := context.WithTimeout(ctx, constants.ModelDownloadTimeout)
	defer stop()

	if err := runtimeClient.WaitForContainerExit(ctx, containerID, constants.ModelDownloadPollInterval); err != nil {
		return fmt.Errorf("model download failed: %w", err)
	}

	logger.InfolnCtx(ctx, "Model downloaded successfully")

	return nil
}

// FindDownloadableModel returns the catalog entry whose ID matches modelID (case-insensitive).
// Only models served by a local provider have weights to download.
func FindDownloadableModel(entries []types.ModelCatalogEntry, modelID string) (*types.ModelCatalogEntry, error) {
	for i := range entries {
		if !strings.EqualFold(entries[i].ID, modelID) {
			continue
		}

		for _, p := range entries[i].Providers {
			if p.DeploymentType == catalogConstants.DeploymentTypeLocal {
				return &entries[i], nil
			}
		}

		return nil, fmt.Errorf("model '%s' is not served by a local provider and cannot be downloaded", modelID)
	}

	return nil, fmt.Errorf("model '%s' not found in the catalog", modelID)
}

// WithXetHint adds a hint to err when the download container was OOM killed, telling the user to
// retry with --disable-xet. Other errors are returned unchanged.
func WithXetHint(err error) error {
	if err == nil || !strings.Contains(err.Error(), "OOM killed") {
		return err
	}

	return fmt.Errorf("%w\nHint: the download ran out of memory; retry with --disable-xet to use a lower-memory download", err)
}

// DownloadModelContainer is a convenience wrapper that starts the download
// container and immediately waits for it to finish. It is used by the local
// (non-worker) deployment path and the standalone `model download` CLI command.
func DownloadModelContainer(ctx context.Context, model, targetDir string) error {
	containerID, err := StartModelDownloadContainer(ctx, model, targetDir)
	if err != nil {
		return err
	}

	return WaitForModelDownload(ctx, containerID)
}
