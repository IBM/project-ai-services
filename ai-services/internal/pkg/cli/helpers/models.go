package helpers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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

var exitCodeRe = regexp.MustCompile(`exited with code (\d+)`)

// describeDownloadError adds the real cause to a download container failure when its exit code is
// known, so callers (CLI, catalog status) show it instead of only "exited with code N".
func describeDownloadError(err error) error {
	if err == nil {
		return nil
	}

	m := exitCodeRe.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}

	switch m[1] {
	case strconv.Itoa(constants.ModelDownloadExitNoSpace):
		return fmt.Errorf("insufficient disk space: %w", err)
	case strconv.Itoa(constants.ModelDownloadExitPermissionDenied):
		return fmt.Errorf("permission denied writing to the models directory: %w", err)
	case strconv.Itoa(constants.ModelDownloadExitNoLocalCopy):
		return fmt.Errorf("download failed and no complete local copy of the model exists: %w", err)
	}

	return err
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
	// The model name is passed as $0 so it is never interpreted by the shell.
	s.Command = []string{"sh", "-c", constants.ModelDownloadScript, model}
	// Not auto-removed: the completion check must read the exit code first, then removes
	// the container itself. With Remove=true the container vanishes on exit and a failed
	// download would be indistinguishable from a successful one.

	// Convert mounts
	s.Mounts = []spec.Mount{
		{
			Type:        "bind",
			Source:      absTargetDir,
			Destination: "/models",
			Options:     []string{"Z"},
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

	done, err := runtimeClient.CheckContainerExit(containerID)

	return done, describeDownloadError(err)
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
		return fmt.Errorf("model download failed: %w", describeDownloadError(err))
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
