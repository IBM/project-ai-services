package podman

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/accelerator/amdgpu"
	"github.com/project-ai-services/ai-services/internal/pkg/accelerator/spyre"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/models"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"go.podman.io/podman/v6/libpod/define"
	"go.podman.io/podman/v6/pkg/bindings"
	"go.podman.io/podman/v6/pkg/bindings/containers"
	"go.podman.io/podman/v6/pkg/bindings/images"
	"go.podman.io/podman/v6/pkg/bindings/kube"
	"go.podman.io/podman/v6/pkg/bindings/pods"
	"go.podman.io/podman/v6/pkg/bindings/secrets"
	"go.podman.io/podman/v6/pkg/bindings/system"
	"go.podman.io/podman/v6/pkg/bindings/volumes"
	"go.podman.io/podman/v6/pkg/domain/entities"
	"go.podman.io/podman/v6/pkg/specgen"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const (
	logChannelBufferSize      = 50
	execCommandFixedArgsCount = 2 // "exec" and containerID
	// shortContainerIDLen is the number of ID characters `podman ps` shows.
	shortContainerIDLen = 12
	// failedContainerLogLines is how many trailing log lines are added to a container failure error.
	failedContainerLogLines = 6
	// failedContainerLogMaxLen caps the length of those lines, as they end up in the catalog status.
	failedContainerLogMaxLen = 500
	// logTailTimeout bounds reading those log lines.
	logTailTimeout = 10 * time.Second
)

// ansiEscapeRe matches ANSI escape sequences such as the colour codes hf writes.
var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

type PodmanClient struct {
	Context context.Context
}

// NewPodmanClient creates and returns a new PodmanClient instance.
func NewPodmanClient() (*PodmanClient, error) {
	// Set XDG_RUNTIME_DIR for non-root users if not already set
	// This is required for rootless Podman to access runtime directories
	euid := os.Geteuid()
	if euid != 0 && os.Getenv("XDG_RUNTIME_DIR") == "" {
		uid := os.Getuid()
		logger.Debugf("Running as non-root user %d, setting XDG_RUNTIME_DIR", uid)
		if err := os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", uid)); err != nil {
			return nil, fmt.Errorf("failed to set XDG_RUNTIME_DIR: %w", err)
		}
	}

	// Default Podman socket URI is unix:///run/podman/podman.sock running on the local machine,
	// but it can be overridden by the CONTAINER_HOST and CONTAINER_SSHKEY environment variable to support remote connections.
	// Please use `podman system connection list` to see available connections.
	// Reference:
	// MacOS instructions running in a remote VM:
	// export CONTAINER_HOST=ssh://root@127.0.0.1:62904/run/podman/podman.sock
	// export CONTAINER_SSHKEY=/Users/manjunath/.local/share/containers/podman/machine/machine
	uri, err := utils.ResolvePodmanURI()
	if err != nil {
		return nil, err
	}

	ctx, err := bindings.NewConnection(context.Background(), uri)
	if err != nil {
		return nil, err
	}

	return &PodmanClient{Context: ctx}, nil
}

// ListImages function to list images (you can expand with more Podman functionalities).
func (pc *PodmanClient) ListImages(ctx context.Context) ([]types.Image, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	imgs, err := images.List(podCtx, nil)
	if err != nil {
		return nil, err
	}

	return toImageList(imgs), nil
}

func (pc *PodmanClient) PullImage(ctx context.Context, image string) error {
	logger.InfofCtx(ctx, "Pulling image %s...\n", image)

	// Create pull options with auth file from environment
	opts := &images.PullOptions{}
	if authFile := os.Getenv("REGISTRY_AUTH_FILE"); authFile != "" {
		opts.Authfile = &authFile
	}

	// podmanCtx merges pc.Context (Podman connection handle) with the caller's
	// ctx (cancellation signal). We cannot pass ctx directly — the Podman SDK
	// requires its connection value which only exists in pc.Context.
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	_, err := images.Pull(podCtx, image, opts)
	if err != nil {
		return fmt.Errorf("failed to pull image %s: %w", image, err)
	}
	logger.InfofCtx(ctx, "Successfully pulled image %s\n", image)

	return nil
}

func (pc *PodmanClient) ListPods(ctx context.Context, filters map[string][]string) ([]types.Pod, error) {
	var listOpts pods.ListOptions

	if len(filters) >= 1 {
		listOpts.Filters = filters
	}

	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	podList, err := pods.List(podCtx, &listOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}

	return toPodsList(podList), nil
}

// podmanCtx derives a child of pc.Context (which carries the podman connection) that
// is cancelled when the caller's ctx is cancelled.
//
// The Podman bindings SDK stores its connection handle under an unexported key in
// pc.Context, so we cannot simply pass callerCtx to kube.PlayWithBody — it would
// have no connection value. Instead we derive from pc.Context (preserving the
// connection) and use context.AfterFunc to mirror cancellation without spawning a
// long-lived goroutine that could leak if the Podman socket hangs indefinitely.
func (pc *PodmanClient) podmanCtx(callerCtx context.Context) (context.Context, context.CancelFunc) {
	// Child of pc.Context so the podman connection value is present.
	ctx, cancel := context.WithCancel(pc.Context)

	// AfterFunc arranges for cancel to be called in its own goroutine when
	// callerCtx is done. The returned stop function unregisters the hook when
	// CreatePod returns normally, preventing a dangling AfterFunc.
	stop := context.AfterFunc(callerCtx, cancel)

	return ctx, func() { stop(); cancel() }
}

func (pc *PodmanClient) CreatePod(ctx context.Context, body io.Reader, opts map[string]string) ([]types.Pod, error) {
	options := &kube.PlayOptions{}

	// Handle start option
	if v, ok := opts["start"]; ok {
		switch v {
		case constants.PodStartOff:
			start := false
			options.Start = &start
		case constants.PodStartOn:
			start := true
			options.Start = &start
		default:
			// by default go with start set to true
			start := true
			options.Start = &start
		}
	}

	// Handle publish option
	if v, ok := opts["publish"]; ok {
		portMappings := strings.Split(v, ",")
		publishPorts := []string{}
		for _, portMapping := range portMappings {
			if portMapping != "" {
				publishPorts = append(publishPorts, portMapping)
			}
		}
		if len(publishPorts) > 0 {
			options.PublishPorts = publishPorts
		}
	}

	// Use a context that carries the podman connection (from pc.Context) but is
	// cancelled when the caller's ctx is cancelled.
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	kubeReport, err := kube.PlayWithBody(podCtx, body, options)
	if err != nil {
		return nil, fmt.Errorf("failed to execute podman kube play: %w", err)
	}

	return toPodsList(kubeReport), nil
}

func (pc *PodmanClient) DeletePod(ctx context.Context, id string, force *bool) error {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	_, err := pods.Remove(podCtx, id, &pods.RemoveOptions{Force: force})
	if err != nil {
		return fmt.Errorf("failed to delete the pod: %w", err)
	}

	return nil
}

func (pc *PodmanClient) InspectContainer(ctx context.Context, nameOrId string) (*types.Container, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	stats, err := containers.Inspect(podCtx, nameOrId, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect container: %w", err)
	}

	if stats == nil {
		return nil, errors.New("got nil stats when doing container inspect")
	}

	return toInspectContainer(stats), nil
}

func (pc *PodmanClient) StopPod(ctx context.Context, id string) error {
	inspectReport, err := pc.InspectPod(ctx, id)
	if err != nil {
		return fmt.Errorf("failed to inspect pod: %w", err)
	}

	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	for _, container := range inspectReport.Containers {
		// skipping infra container as it will be stopped when other containers are stopped
		if container.ID != inspectReport.InfraContainerID {
			err := containers.Stop(podCtx, container.ID, nil)
			if err != nil {
				return fmt.Errorf("failed to stop pod container %s; err: %w", container.ID, err)
			}
		}
	}
	_, err = pods.Stop(podCtx, id, &pods.StopOptions{})
	if err != nil {
		return fmt.Errorf("failed to stop the pod: %w", err)
	}

	return nil
}

func (pc *PodmanClient) StartPod(ctx context.Context, id string) error {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	_, err := pods.Start(podCtx, id, &pods.StartOptions{})
	if err != nil {
		return fmt.Errorf("failed to start the pod: %w", err)
	}

	return nil
}

func (pc *PodmanClient) InspectPod(ctx context.Context, nameOrID string) (*types.Pod, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	podInspectReport, err := pods.Inspect(podCtx, nameOrID, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect the pod: %w", err)
	}

	return toPodInspectReport(podInspectReport), nil
}

// streamContainerLogs streams logs from a container using channels.
func (pc *PodmanClient) streamContainerLogs(ctx context.Context, containerNameOrID string) error {
	opts := &containers.LogOptions{
		Follow: utils.BoolPtr(true),
		Stderr: utils.BoolPtr(true),
		Stdout: utils.BoolPtr(true),
	}

	stdoutChan := make(chan string, logChannelBufferSize)
	stderrChan := make(chan string, logChannelBufferSize)

	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	logsCtx, cancelLogs := context.WithCancel(podCtx)
	defer cancelLogs()

	// Channel to signal goroutine completion
	done := make(chan struct{})

	go func() {
		defer close(done)
		waitDone := make(chan struct{})
		go func() {
			defer close(waitDone)
			_, err := containers.Wait(logsCtx, containerNameOrID, nil)
			if err == nil {
				// Container exited, cancel the logs streaming
				cancelLogs()
			}
		}()

		// Stream logs
		_ = containers.Logs(logsCtx, containerNameOrID, opts, stdoutChan, stderrChan)

		// Wait for container wait to complete
		<-waitDone
	}()

	// passing both contexts so it respects Ctrl+C and container exit
	pc.printLogsFromChannels(ctx, logsCtx, stdoutChan, stderrChan)

	// Wait for goroutine to complete
	<-done

	return nil
}

// printLogsFromChannels reads from stdout and stderr channels and prints logs.
func (pc *PodmanClient) printLogsFromChannels(parentCtx, logsCtx context.Context, stdoutChan, stderrChan <-chan string) {
	for {
		select {
		case <-parentCtx.Done():
			// Parent context cancelled (e.g., Ctrl+C)
			return
		case <-logsCtx.Done():
			// Logs context cancelled (e.g., container exited)
			return
		case line, ok := <-stdoutChan:
			if !ok {
				return
			}
			logger.Infoln(line)
		case line, ok := <-stderrChan:
			if !ok {
				return
			}
			logger.Infoln(line)
		}
	}
}

// PodLogs retrieves logs for all non-infra containers in a pod.
// When stream is true it follows logs until interrupted (prints to logger).
// When stream is false it snapshots current logs and returns all lines.
func (pc *PodmanClient) PodLogs(ctx context.Context, podNameOrID string, stream bool) ([]string, error) {
	if podNameOrID == "" {
		return nil, errors.New("pod name or ID cannot be empty")
	}

	podInspect, err := pc.InspectPod(ctx, podNameOrID)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect pod: %w", err)
	}

	if len(podInspect.Containers) == 0 {
		return nil, errors.New("no containers found in pod")
	}

	if stream {
		return nil, pc.streamPodLogs(ctx, podInspect)
	}

	return pc.collectPodLogs(ctx, podInspect)
}

// streamPodLogs streams logs for all non-infra containers in the pod until
// interrupted (Ctrl+C / SIGTERM).
func (pc *PodmanClient) streamPodLogs(ctx context.Context, podInspect *types.Pod) error {
	// Install signal handling once for the entire streaming session so that
	// Ctrl+C / SIGTERM stops the tail gracefully, regardless of how many
	// containers are in the pod.
	sigCtx, stopSignal := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignal()

	for _, container := range podInspect.Containers {
		if container.ID == podInspect.InfraContainerID {
			continue
		}

		logger.Infof("Streaming logs for container: %s", container.Name)

		if err := pc.streamContainerLogs(sigCtx, container.ID); err != nil {
			return fmt.Errorf("error reading logs for container %s: %w", container.Name, err)
		}

		if sigCtx.Err() == context.Canceled || sigCtx.Err() == context.DeadlineExceeded {
			return nil
		}
	}

	return nil
}

// collectPodLogs snapshots the current logs for all non-infra containers and
// returns all lines.
func (pc *PodmanClient) collectPodLogs(ctx context.Context, podInspect *types.Pod) ([]string, error) {
	var lines []string

	for _, container := range podInspect.Containers {
		if container.ID == podInspect.InfraContainerID {
			continue
		}

		if err := pc.collectContainerLogs(ctx, container.ID, false, func(line string) {
			lines = append(lines, line)
		}); err != nil {
			return nil, fmt.Errorf("error reading logs for container %s: %w", container.Name, err)
		}
	}

	return lines, nil
}

// collectContainerLogs opens a log stream for a single container and invokes onLine for each received log line.
func (pc *PodmanClient) collectContainerLogs(ctx context.Context, containerID string, follow bool, onLine func(string)) error {
	opts := &containers.LogOptions{
		Follow: utils.BoolPtr(follow),
		Stderr: utils.BoolPtr(true),
		Stdout: utils.BoolPtr(true),
	}

	stdoutChan := make(chan string, logChannelBufferSize)
	stderrChan := make(chan string, logChannelBufferSize)

	podCtx, cancel := pc.podmanCtx(ctx)

	go func() {
		defer cancel()
		defer close(stdoutChan)
		defer close(stderrChan)
		_ = containers.Logs(podCtx, containerID, opts, stdoutChan, stderrChan)
	}()

	for stdoutChan != nil || stderrChan != nil {
		select {
		case <-ctx.Done():
			return nil
		case line, ok := <-stdoutChan:
			if !ok {
				stdoutChan = nil

				continue
			}
			onLine(line)
		case line, ok := <-stderrChan:
			if !ok {
				stderrChan = nil

				continue
			}
			onLine(line)
		}
	}

	return nil
}

func (pc *PodmanClient) PodExists(ctx context.Context, nameOrID string) (bool, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	return pods.Exists(podCtx, nameOrID, nil)
}

func (pc *PodmanClient) ContainerLogs(ctx context.Context, containerNameOrID string) error {
	if containerNameOrID == "" {
		return fmt.Errorf("container name or ID required to fetch logs")
	}

	// Creating context here that listens for Ctrl+C
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	return pc.streamContainerLogs(sigCtx, containerNameOrID)
}

func (pc *PodmanClient) ContainerExists(ctx context.Context, nameOrID string) (bool, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	return containers.Exists(podCtx, nameOrID, nil)
}

// StartContainerWithSpec creates and starts a container from the given spec,
// returning the container ID immediately without waiting for the container to
// exit. The caller polls the container state separately (e.g. via containers.Inspect).
func (pc *PodmanClient) StartContainerWithSpec(ctx context.Context, s *specgen.SpecGenerator) (string, error) {
	createResponse, err := containers.CreateWithSpec(pc.Context, s, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create container: %w", err)
	}

	containerID := createResponse.ID
	if err := containers.Start(pc.Context, containerID, nil); err != nil {
		// Best-effort remove to avoid an orphaned created-but-not-started container.
		_, _ = containers.Remove(pc.Context, containerID, nil)

		return "", fmt.Errorf("failed to start container: %w", err)
	}

	return containerID, nil
}

// CheckContainerExit inspects the container once and returns immediately. It reports done=false
// while the container is still running. Once the container has exited it is removed, and the
// returned error is non-nil if the exit code was non-zero. The error ends with the last lines the
// container logged, which is where the real cause (for example "No space left on device") is.
func (pc *PodmanClient) CheckContainerExit(containerID string) (bool, error) {
	data, err := containers.Inspect(pc.Context, containerID, nil)
	if err != nil {
		return false, fmt.Errorf("failed to inspect container %s: %w", containerID, err)
	}

	if !hasExited(data.State) {
		return false, nil
	}

	exitErr := exitCodeError(containerID, data.State)
	if exitErr != nil {
		// Read the logs before the container, and with it its logs, is removed.
		if tail := pc.lastLogLines(containerID, failedContainerLogLines); tail != "" {
			exitErr = fmt.Errorf("%w: %s", exitErr, tail)
		}
	}

	_, _ = containers.Remove(pc.Context, containerID, nil)

	return true, exitErr
}

// lastLogLines returns the last n readable log lines of the container joined with " | ", capped at
// failedContainerLogMaxLen characters, or "" if they cannot be read. It is best effort: it only adds
// detail to an error already being reported.
//
// The container runs with a TTY, so progress bars redraw with "\r" and are coloured with ANSI codes.
// Each line is split on "\r", stripped of ANSI sequences and dropped if empty. When over the cap the
// end is kept, because that is where the cause is.
func (pc *PodmanClient) lastLogLines(containerID string, n int) string {
	ctx, cancel := context.WithTimeout(pc.Context, logTailTimeout)
	defer cancel()

	var lines []string

	// An error here only means no extra detail, so it is ignored.
	_ = pc.collectContainerLogs(ctx, containerID, false, func(line string) {
		for _, part := range strings.FieldsFunc(line, func(r rune) bool { return r == '\r' || r == '\n' }) {
			if part = strings.TrimSpace(ansiEscapeRe.ReplaceAllString(part, "")); part != "" {
				lines = append(lines, part)
			}
		}
	})

	tail := []rune(strings.Join(lines[max(0, len(lines)-n):], " | "))
	if len(tail) > failedContainerLogMaxLen {
		return "..." + string(tail[len(tail)-failedContainerLogMaxLen:])
	}

	return string(tail)
}

// WaitForContainerExit blocks, polling CheckContainerExit, until the container has exited.
//
// If ctx is cancelled or its deadline passes, the container is force-removed (which stops it)
// and an error wrapping ctx.Err() is returned, so callers can tell it from a container failure.
func (pc *PodmanClient) WaitForContainerExit(ctx context.Context, containerID string, pollInterval time.Duration) error {
	for {
		done, err := pc.CheckContainerExit(containerID)
		if done || err != nil {
			return err
		}

		select {
		case <-ctx.Done():
			_ = pc.RemoveContainer(containerID)

			return fmt.Errorf("wait for container %s aborted: %w", containerID, ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

// RemoveContainer force-removes the container, which stops it if it is running.
// A container that no longer exists is not an error.
func (pc *PodmanClient) RemoveContainer(containerID string) error {
	_, err := containers.Remove(pc.Context, containerID, new(containers.RemoveOptions).WithForce(true).WithIgnore(true))

	return err
}

func (pc *PodmanClient) ListRoutes(_ context.Context, _ string) ([]types.Route, error) {
	logger.Errorf("unsupported method called!")

	return nil, fmt.Errorf("unsupported method")
}

func (pc *PodmanClient) ListCRD(ctx context.Context, _ *unstructured.UnstructuredList, _ map[string][]string) ([]types.CRDResource, error) {
	logger.ErrorlnCtx(ctx, "unsupported method called!")

	return nil, fmt.Errorf("unsupported method")
}

func (pc *PodmanClient) DeleteNamespace(ctx context.Context, _ string) error {
	logger.ErrorlnCtx(ctx, "unsupported method called!")

	return fmt.Errorf("unsupported method")
}

func (pc *PodmanClient) DeletePVCs(_ context.Context, _ string) error {
	logger.Errorf("unsupported method called!")

	return fmt.Errorf("unsupported method")
}

func (pc *PodmanClient) DeleteSecrets(_ context.Context, _ string) error {
	logger.Errorf("unsupported method called!")

	return fmt.Errorf("unsupported method")
}

func (pc *PodmanClient) DeleteSecret(ctx context.Context, name string) error {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	err := secrets.Remove(podCtx, name)
	if err != nil {
		return fmt.Errorf("failed to remove secret: %w", err)
	}

	return nil
}

func (pc *PodmanClient) DeleteVolume(ctx context.Context, name string) error {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	err := volumes.Remove(podCtx, name, nil)
	if err != nil {
		return fmt.Errorf("failed to remove volume: %w", err)
	}

	return nil
}

func (pc *PodmanClient) VolumeExists(ctx context.Context, nameOrID string) (bool, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	return volumes.Exists(podCtx, nameOrID, nil)
}

func (pc *PodmanClient) ListSecrets(ctx context.Context, filters map[string][]string) ([]string, error) {
	var listOpts secrets.ListOptions
	if len(filters) >= 1 {
		listOpts.Filters = filters
	}

	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	secretList, err := secrets.List(podCtx, &listOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to list secrets: %w", err)
	}

	secretIDorNames := make([]string, 0, len(secretList))
	for _, sec := range secretList {
		secretIDorNames = append(secretIDorNames, sec.ID)
	}

	return secretIDorNames, nil
}

func (pc *PodmanClient) SecretExists(ctx context.Context, nameOrID string) (bool, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	return secrets.Exists(podCtx, nameOrID)
}

// CreateSecret stores a Kubernetes Secret document as a Podman secret, replacing any secret of
// the same name. `kube play` only reads secrets in that form (see kube.VolumeFromSecret), so a
// pod can mount or reference it exactly like a Secret created by a template.
func (pc *PodmanClient) CreateSecret(ctx context.Context, name string, data map[string][]byte, labels map[string]string) error {
	doc, err := yaml.Marshal(&corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Type:       corev1.SecretTypeOpaque,
		Data:       data,
	})
	if err != nil {
		return fmt.Errorf("failed to encode secret %q: %w", name, err)
	}

	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	replace := true
	if _, err := secrets.Create(podCtx, bytes.NewReader(doc), &secrets.CreateOptions{
		Name:    &name,
		Labels:  labels,
		Replace: &replace,
	}); err != nil {
		return fmt.Errorf("failed to create secret %q: %w", name, err)
	}

	return nil
}

func (pc *PodmanClient) UpdateSecret(_ context.Context, _, _ string, _ map[string][]byte) error {
	logger.ErrorfCtx(pc.Context, "unsupported method called!")

	return fmt.Errorf("unsupported method")
}

func (pc *PodmanClient) GetNamespace(_ context.Context) (string, error) {
	logger.ErrorfCtx(pc.Context, "unsupported method called!")

	return "", fmt.Errorf("unsupported method")
}

// Type returns the runtime type for PodmanClient.
func (pc *PodmanClient) Type() types.RuntimeType {
	return types.RuntimeTypePodman
}

// GetSystemInfo retrieves system resource information including CPU, memory, and accelerators.
func (pc *PodmanClient) GetSystemInfo(ctx context.Context) (*models.SystemInfo, error) {
	sysInfo := &models.SystemInfo{}

	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	// Get Podman system info for CPU and memory
	info, err := system.Info(podCtx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get system info: %w", err)
	}

	// Extract CPU and memory information
	if info.Host != nil {
		totalCPUs := int(info.Host.CPUs)
		idlePercent := 0.0

		if info.Host.CPUUtilization != nil {
			idlePercent = info.Host.CPUUtilization.IdlePercent
		}

		// Calculate available CPUs: available = (total * idle_percent) / 100
		availableCPUs := (float64(totalCPUs) * idlePercent) / constants.PercentageDivisor

		sysInfo.CPU = &models.CPUInfo{
			Total:     totalCPUs,
			Available: availableCPUs,
		}

		sysInfo.Memory = &models.MemoryInfo{
			TotalBytes:     info.Host.MemTotal,
			AvailableBytes: info.Host.MemFree,
		}
	}

	// Populate accelerator information (Spyre cards)
	sysInfo.Accelerators = getAcceleratorInfo(ctx)

	return sysInfo, nil
}

// getAcceleratorInfo retrieves accelerator availability information for Podman.
// It reports both Spyre cards and AMD GPUs if present.
func getAcceleratorInfo(ctx context.Context) map[string]*models.AcceleratorInfo {
	accelerators := make(map[string]*models.AcceleratorInfo)

	if info := spyreAccelerators(ctx); info != nil {
		accelerators[constants.SpyreResourceName] = info
	}

	if info := amdAccelerators(ctx); info != nil {
		accelerators[constants.AMDGPUResourceName] = info
	}

	return accelerators
}

// spyreAccelerators returns Spyre card availability, or nil when no cards are present.
func spyreAccelerators(ctx context.Context) *models.AcceleratorInfo {
	totalCards, err := spyre.ListCards(ctx)
	if err != nil {
		logger.ErrorfCtx(ctx, "Could not list Spyre cards: %v", err)

		return nil
	}

	total := len(totalCards)
	if total == 0 {
		return nil
	}

	availableCards, err := spyre.FindFreeCards(ctx)
	if err != nil {
		logger.ErrorfCtx(ctx, "Could not find available Spyre cards: %v", err)

		return &models.AcceleratorInfo{Total: total, Available: 0}
	}

	return &models.AcceleratorInfo{Total: total, Available: len(availableCards)}
}

// amdAccelerators returns AMD GPU availability, or nil when no GPUs are present.
func amdAccelerators(ctx context.Context) *models.AcceleratorInfo {
	totalDevices, err := amdgpu.ListDevices(ctx)
	if err != nil {
		logger.ErrorfCtx(ctx, "Could not list AMD GPU devices: %v", err)

		return nil
	}

	total := len(totalDevices)
	if total == 0 {
		return nil
	}

	freeDevices, err := amdgpu.FindFreeDevices(ctx)
	if err != nil {
		logger.ErrorfCtx(ctx, "Could not find available AMD GPU devices: %v", err)

		return &models.AcceleratorInfo{Total: total, Available: 0}
	}

	return &models.AcceleratorInfo{Total: total, Available: len(freeDevices)}
}

// GetPodResources retrieves resource usage and Spyre cards for a pod in a single call.
func (pc *PodmanClient) GetPodResources(ctx context.Context, nameOrID string) (*types.PodResources, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	// Inspect the pod to get its details
	podInspect, err := pods.Inspect(podCtx, nameOrID, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect pod: %w", err)
	}

	if len(podInspect.Containers) == 0 {
		return &types.PodResources{
			CPU:        0,
			MemUsage:   0,
			SpyreCards: []string{},
		}, nil
	}

	// Get stats and Spyre cards for all containers in the pod (excluding infra container)
	return pc.aggregateContainerResourcesWithStats(ctx, podInspect)
}

// aggregateContainerResourcesWithStats collects and aggregates resources from all non-infra containers using podman stats.
func (pc *PodmanClient) aggregateContainerResourcesWithStats(ctx context.Context, podInspect *entities.PodInspectReport) (*types.PodResources, error) {
	podCtx, cancel := pc.podmanCtx(ctx)
	defer cancel()

	var totalMemUsage uint64
	var totalCPUs float64
	spyreCards := []string{}

	for _, container := range podInspect.Containers {
		// Skip infra container
		if container.ID == podInspect.InfraContainerID {
			continue
		}

		// Get container stats for actual CPU and memory usage using podman stats
		statsChan, err := containers.Stats(podCtx, []string{container.ID}, &containers.StatsOptions{
			Stream: utils.BoolPtr(false), // Get a single snapshot, not streaming
		})
		if err != nil {
			return nil, fmt.Errorf("failed to get stats for container %s: %w", container.Name, err)
		}

		// Read from the stats channel (non-streaming mode returns one report)
		statsReport, ok := <-statsChan
		if ok && statsReport.Error != nil {
			return nil, fmt.Errorf("error in stats report for container %s: %v", container.Name, statsReport.Error)
		}
		if ok && len(statsReport.Stats) > 0 {
			stats := statsReport.Stats[0]

			// Accumulate memory usage (in bytes)
			totalMemUsage += stats.MemUsage

			// Accumulate CPU usage
			// The CPU field is a percentage (e.g., 150.0 = 1.5 CPUs)
			// Convert percentage to CPUs by dividing by 100
			totalCPUs += stats.CPU / constants.PercentageDivisor
		}

		// Inspect container to get Spyre card annotations
		containerInspect, err := containers.Inspect(podCtx, container.ID, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to inspect container %s: %w", container.Name, err)
		}

		// Collect Spyre card PCI addresses from annotations
		collectSpyreCards(containerInspect, &spyreCards)
	}

	return &types.PodResources{
		CPU:        totalCPUs,
		MemUsage:   totalMemUsage,
		SpyreCards: spyreCards,
	}, nil
}

// collectSpyreCards extracts Spyre card PCI addresses from container environment variables.
func collectSpyreCards(containerInspect *define.InspectContainerData, spyreCards *[]string) {
	if containerInspect.Config == nil || containerInspect.Config.Env == nil {
		return
	}
	addrs := spyre.ParseEnvVarAddresses(containerInspect.Config.Env, string(constants.PCIAddressKey), " ")
	*spyreCards = append(*spyreCards, addrs...)
}

// ExecInContainer executes a command in a container using podman exec command.
// Note: Using exec.Command instead of SDK because the SDK's exec API is complex
// and requires handlers.ExecCreateConfig which is not easily accessible.
func (pc *PodmanClient) ExecInContainer(containerID string, cmd []string) error {
	// Build podman exec command
	args := make([]string, 0, execCommandFixedArgsCount+len(cmd))
	args = append(args, "exec", containerID)
	args = append(args, cmd...)

	execCmd := exec.CommandContext(pc.Context, "podman", args...)
	output, err := execCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("command failed: %w, output: %s", err, string(output))
	}

	return nil
}

// ExecInContainerWithOutput executes a command in a container and returns the output.
func (pc *PodmanClient) ExecInContainerWithOutput(containerID string, cmd []string) (string, error) {
	// Build podman exec command
	args := make([]string, 0, execCommandFixedArgsCount+len(cmd))
	args = append(args, "exec", containerID)
	args = append(args, cmd...)

	execCmd := exec.CommandContext(pc.Context, "podman", args...)
	output, err := execCmd.CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("command failed: %w, output: %s", err, string(output))
	}

	return string(output), nil
}

// ExecInContainerWithEnv executes a command in a container with environment variables.
// This is used to pass sensitive data like passwords without exposing them in process lists.
// Environment variables are set inline in the shell command to avoid exposure.
func (pc *PodmanClient) ExecInContainerWithEnv(containerID string, env map[string]string, script string) error {
	// Build environment variable assignments for the shell
	envVars := make([]string, 0, len(env))
	for key, value := range env {
		// Use single quotes to prevent shell expansion, escape any single quotes in the value
		escapedValue := strings.ReplaceAll(value, "'", "'\\''")
		envVars = append(envVars, fmt.Sprintf("%s='%s'", key, escapedValue))
	}

	// Combine env vars with the script
	fullScript := strings.Join(envVars, " ") + " " + script

	return pc.ExecInContainer(containerID, []string{"sh", "-c", fullScript})
}

// CopyDirToContainer copies a directory to a container using podman cp command.
// Note: Using exec.Command instead of SDK because the SDK's copy API requires
// tar archive handling which is complex.
func (pc *PodmanClient) CopyDirToContainer(containerID, srcDir, destDir string) error {
	// Verify source directory exists
	if _, err := os.Stat(srcDir); os.IsNotExist(err) {
		return fmt.Errorf("source directory does not exist: %s", srcDir)
	}

	// Use podman cp command to copy directory
	// Format: podman cp <src>/. <container>:<dest>
	// The "/." ensures we copy the contents of the directory, not the directory itself
	cpCmd := exec.CommandContext(pc.Context, "podman", "cp", srcDir+"/.", fmt.Sprintf("%s:%s", containerID, destDir))
	output, err := cpCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to copy directory: %w, output: %s", err, string(output))
	}

	return nil
}

// CreateSidecarContainer creates a sidecar container in the specified pod.
// Returns the container ID of the created sidecar.
func (pc *PodmanClient) CreateSidecarContainer(podID, sidecarName, image string, command []string) (string, error) {
	s := &specgen.SpecGenerator{
		ContainerBasicConfig: specgen.ContainerBasicConfig{
			Name:    sidecarName,
			Remove:  utils.BoolPtr(true), // Auto-remove container when stopped
			Command: command,
			Pod:     podID,
		},
		ContainerStorageConfig: specgen.ContainerStorageConfig{
			Image: image,
		},
		ContainerHealthCheckConfig: specgen.ContainerHealthCheckConfig{
			// Set HealthConfig to nil to disable health checks
			HealthConfig: nil,
			// Set HealthLogDestination to /tmp to satisfy directory requirement
			HealthLogDestination: "/tmp",
		},
	}

	createResponse, err := containers.CreateWithSpec(pc.Context, s, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create sidecar container: %w", err)
	}

	containerID := createResponse.ID
	if err := containers.Start(pc.Context, containerID, nil); err != nil {
		return "", fmt.Errorf("failed to start sidecar container: %w", err)
	}

	return containerID, nil
}

// StopContainer stops a container by ID.
func (pc *PodmanClient) StopContainer(containerID string) error {
	return containers.Stop(pc.Context, containerID, nil)
}

// SidecarExecutor is a function type that performs operations using a sidecar container.
type SidecarExecutor func(ctx context.Context, containerID string) error

// ManageSidecarLifecycle manages the complete lifecycle of a sidecar container.
// It creates the sidecar, executes the provided function, and ensures cleanup.
func (pc *PodmanClient) ManageSidecarLifecycle(podID, sidecarName, image string, command []string, executor SidecarExecutor) error {
	// Create and start sidecar container
	containerID, err := pc.CreateSidecarContainer(podID, sidecarName, image, command)
	if err != nil {
		return fmt.Errorf("failed to create and start sidecar: %w", err)
	}

	// Ensure cleanup happens
	defer func() {
		logger.Infoln("Cleaning up sidecar container...")
		stopErr := pc.StopContainer(containerID)
		if stopErr != nil {
			logger.Warningf("Failed to stop sidecar container %s: %v\n", containerID, stopErr)
		}
		// Note: Container has Remove=true, so it will be auto-removed when stopped
		logger.Infoln("Sidecar container cleanup completed")
	}()

	// Execute the provided function with the sidecar
	return executor(pc.Context, containerID)
}

// ExecInContainerWithCmd executes a command in the named container inside the
// given pod and returns stdout. On Podman, the container is addressed as
// "<podName>-<containerName>" (the naming convention Podman uses for pod members).
func (pc *PodmanClient) ExecInContainerWithCmd(_ context.Context, podName, containerName string, cmd []string) (string, error) {
	return pc.ExecInContainerWithOutput(podName+"-"+containerName, cmd)
}

// hasExited reports whether the container has really exited. Only then is ExitCode valid:
// other states (running, stopping, removing, paused, created) report 0 and must not be
// mistaken for success.
func hasExited(state *define.InspectContainerState) bool {
	return state.Status == define.ContainerStateExited.String() || state.Status == define.ContainerStateStopped.String()
}

// exitCodeError returns nil for a zero exit code, otherwise an error with the exit code and
// any OOM or container error details.
func exitCodeError(containerID string, state *define.InspectContainerState) error {
	if state.ExitCode == 0 {
		return nil
	}

	if len(containerID) > shortContainerIDLen {
		containerID = containerID[:shortContainerIDLen]
	}

	msg := fmt.Sprintf("container %s exited with code %d", containerID, state.ExitCode)
	if state.OOMKilled {
		msg += " (OOM killed)"
	}
	if state.Error != "" {
		msg += ": " + state.Error
	}

	return errors.New(msg)
}
