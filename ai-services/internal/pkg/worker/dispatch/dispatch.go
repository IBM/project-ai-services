// Package dispatch implements the worker-side command dispatcher.
//
// When the gRPC CommandStream delivers a Command from the control plane, the
// worker calls Dispatcher.Dispatch: the payload is decoded, the appropriate
// local runtime.Runtime method is called, and a CommandResult is returned to
// be sent back on the stream.
//
// Each command runs with its own cancellable context derived from the stream
// context. When the control plane sends COMMAND_TYPE_CANCEL carrying the ID
// of an in-flight command, the Dispatcher cancels that command's context so
// the worker stops the work immediately (Helm install aborts, model download
// container is stopped, etc.).
//
// The dispatcher is intentionally runtime-agnostic — the same Command envelope
// is used for podman and openshift; the runtime implementation handles the
// underlying differences transparently.
package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/project-ai-services/ai-services/internal/pkg/cli/helpers"
	helmutil "github.com/project-ai-services/ai-services/internal/pkg/helm"
	"github.com/project-ai-services/ai-services/internal/pkg/httpproxy"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	openshiftRuntime "github.com/project-ai-services/ai-services/internal/pkg/runtime/openshift"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	workercaddy "github.com/project-ai-services/ai-services/internal/pkg/worker/caddy"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/payload"
	workerpb "github.com/project-ai-services/ai-services/internal/pkg/worker/proto"
)

// maxCancelTombstonesWarn is the tombstone count above which a warning is logged.
const maxCancelTombstonesWarn = 10

// Dispatcher routes commands to the local runtime and tracks in-flight
// commands so they can be cancelled by COMMAND_TYPE_CANCEL.
type Dispatcher struct {
	workerName string // included in dispatch logs to identify the worker
	mu         sync.Mutex
	inflight   map[string]context.CancelFunc // commandID → cancel
	cancelled  map[string]struct{}           // tombstones for cancels that arrived before register()
}

// New returns a ready-to-use Dispatcher. workerName is included in its log lines.
func New(workerName string) *Dispatcher {
	return &Dispatcher{
		workerName: workerName,
		inflight:   make(map[string]context.CancelFunc),
		cancelled:  make(map[string]struct{}),
	}
}

// register creates a per-command context derived from parent, stores its cancel
// func keyed by commandID, and returns the derived context. If a cancel arrived
// before register was called (tombstone exists), it returns an already-cancelled context.
func (d *Dispatcher) register(parent context.Context, commandID string) context.Context {
	ctx, cancel := context.WithCancel(parent)
	d.mu.Lock()
	if _, wasCancelled := d.cancelled[commandID]; wasCancelled {
		delete(d.cancelled, commandID)
		d.mu.Unlock()
		cancel()

		return ctx
	}
	d.inflight[commandID] = cancel
	d.mu.Unlock()

	return ctx
}

// deregister removes the command from inflight and cancelled maps and calls cancel() to
// release the context node from the parent tree (avoids a context leak).
func (d *Dispatcher) deregister(commandID string) {
	d.mu.Lock()
	cancel, ok := d.inflight[commandID]
	delete(d.inflight, commandID)
	d.mu.Unlock()

	if ok {
		cancel()
	}
}

// cancelCommand signals the in-flight command to stop, or records a tombstone
// in cancelled if the command has not called register() yet.
func (d *Dispatcher) cancelCommand(commandID string) {
	d.mu.Lock()
	cancel, ok := d.inflight[commandID]
	if ok {
		delete(d.inflight, commandID)
	} else {
		d.cancelled[commandID] = struct{}{}
		if n := len(d.cancelled); n > maxCancelTombstonesWarn {
			slog.Warn("dispatch: unusually high number of pre-register cancel tombstones; possible stale-cancel or control-plane retry storm",
				"count", n)
		}
	}
	d.mu.Unlock()

	if ok {
		cancel()
	}
}

// Dispatch routes cmd to the appropriate local runtime method and returns the
// CommandResult to send back on the stream. It never returns an error — all
// failures are encoded as CommandResult{Success: false, Error: "..."} so the
// control plane always gets a response and its blocking send() can unblock.
// pr may be nil for runtimes that do not support proxy route management (e.g. OpenShift).
func (d *Dispatcher) Dispatch(streamCtx context.Context, rt runtime.Runtime, pr *workercaddy.ProxyRouter, cmd *workerpb.Command) *workerpb.CommandResult {
	// Ensure the per-command context carries the requestID so every log line
	// emitted inside handle() is automatically correlated to the originating
	// HTTP request — even when the worker is a remote pod.
	baseCtx := streamCtx
	if rid := cmd.GetRequestId(); rid != "" {
		baseCtx = context.WithValue(streamCtx, logger.RequestIDKey, rid)
	}

	// CANCEL is handled inline — it signals another command's context and
	// returns immediately without creating its own per-command context.
	if cmd.GetType() == workerpb.CommandType_COMMAND_TYPE_CANCEL {
		var req payload.CancelCommand
		if err := json.Unmarshal(cmd.GetPayload(), &req); err != nil {
			logger.ErrorfCtx(baseCtx, "dispatch: worker=%q cancel id=%s failed to decode payload: %v",
				d.workerName, cmd.GetCommandId(), err)

			return failResult(cmd.GetCommandId(), fmt.Errorf("cancel: decode payload: %w", err))
		}

		logger.InfofCtx(baseCtx, "dispatch: worker=%q received cancel id=%s for command id=%s",
			d.workerName, cmd.GetCommandId(), req.CommandID)

		d.cancelCommand(req.CommandID)

		return okResult(cmd.GetCommandId(), nil)
	}

	// All other commands get their own cancellable context so COMMAND_TYPE_CANCEL
	// can abort them mid-flight without touching the stream context.
	ctx := d.register(baseCtx, cmd.GetCommandId())
	defer d.deregister(cmd.GetCommandId())

	logger.InfofCtx(ctx, "dispatch: worker=%q starting command id=%s type=%s",
		d.workerName, cmd.GetCommandId(), cmd.GetType())

	data, err := handle(ctx, rt, pr, cmd)
	if err != nil {
		logger.ErrorfCtx(ctx, "dispatch: worker=%q command id=%s type=%s failed: %v",
			d.workerName, cmd.GetCommandId(), cmd.GetType(), err)

		return failResult(cmd.GetCommandId(), err)
	}

	logger.InfofCtx(ctx, "dispatch: worker=%q command id=%s type=%s done",
		d.workerName, cmd.GetCommandId(), cmd.GetType())

	return okResult(cmd.GetCommandId(), data)
}

// defaultHelmTimeout is used when the caller does not supply a timeout.
const defaultHelmTimeout = 20 * time.Minute

// ─── router ───────────────────────────────────────────────────────────────────

// handle routes cmd to the appropriate runtime method and returns the result.
// NOTE: ctx is cancelled by deregister() on return — handlers must not spawn
// background goroutines that inherit ctx and expect to outlive this call.
//
//nolint:gocognit,cyclop,funlen // large switch is unavoidable for a flat dispatch table
func handle(ctx context.Context, rt runtime.Runtime, pr *workercaddy.ProxyRouter, cmd *workerpb.Command) ([]byte, error) {
	if data, handled, err := handleMock(rt, cmd); handled {
		return data, err
	}

	p := cmd.GetPayload()

	switch cmd.GetType() {
	// ── Images ────────────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_LIST_IMAGES:
		logger.DebugfCtx(ctx, "worker: listing images")
		images, err := rt.ListImages(ctx)

		return marshalOr(images, err)

	case workerpb.CommandType_COMMAND_TYPE_PULL_IMAGE:
		var req payload.PullImage
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode pull_image payload: %w", err)
		}

		logger.InfofCtx(ctx, "worker: pulling image %q", req.Image)

		if err := rt.PullImage(ctx, req.Image); err != nil {
			return nil, fmt.Errorf("pull image %q: %w", req.Image, err)
		}

		return nil, nil

	// ── Pods ──────────────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_LIST_PODS:
		var req payload.ListPods
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode list_pods payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: listing pods namespace=%q", req.Namespace)
		pods, err := nrt.ListPods(ctx, req.Filters)

		return marshalOr(pods, err)

	case workerpb.CommandType_COMMAND_TYPE_CREATE_POD:
		var req payload.CreatePod
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode create_pod payload: %w", err)
		}
		logger.InfofCtx(ctx, "worker: creating pod")
		pods, err := rt.CreatePod(ctx, bytes.NewReader(req.Body), req.Opts)

		return marshalOr(pods, err)

	case workerpb.CommandType_COMMAND_TYPE_DELETE_POD:
		var req payload.DeletePod
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode delete_pod payload: %w", err)
		}

		logger.InfofCtx(ctx, "worker: deleting pod id=%q force=%v", req.ID, req.Force)

		if err := rt.DeletePod(ctx, req.ID, req.Force); err != nil {
			return nil, fmt.Errorf("delete pod %q: %w", req.ID, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_STOP_POD:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode stop_pod payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: stopping pod %q namespace=%q", req.NameOrID, req.Namespace)

		if err := nrt.StopPod(ctx, req.NameOrID); err != nil {
			return nil, fmt.Errorf("stop pod %q: %w", req.NameOrID, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_START_POD:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode start_pod payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: starting pod %q namespace=%q", req.NameOrID, req.Namespace)

		if err := nrt.StartPod(ctx, req.NameOrID); err != nil {
			return nil, fmt.Errorf("start pod %q: %w", req.NameOrID, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_INSPECT_POD:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode inspect_pod payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: inspecting pod %q namespace=%q", req.NameOrID, req.Namespace)
		pod, err := nrt.InspectPod(ctx, req.NameOrID)

		return marshalOr(pod, err)

	case workerpb.CommandType_COMMAND_TYPE_POD_EXISTS:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode pod_exists payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: checking pod existence %q namespace=%q", req.NameOrID, req.Namespace)
		exists, err := nrt.PodExists(ctx, req.NameOrID)

		return marshalOr(exists, err)

	case workerpb.CommandType_COMMAND_TYPE_POD_LOGS:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode pod_logs payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.DebugfCtx(ctx, "worker: fetching logs for pod %q namespace=%q", req.NameOrID, req.Namespace)
		logsLines, err := nrt.PodLogs(ctx, req.NameOrID, false)

		return marshalOr(logsLines, err)

	case workerpb.CommandType_COMMAND_TYPE_GET_POD_RESOURCES:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode get_pod_resources payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: getting resources for pod %q namespace=%q", req.NameOrID, req.Namespace)
		pr, err := nrt.GetPodResources(ctx, req.NameOrID)

		return marshalOr(pr, err)

	// ── Secrets ───────────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_LIST_SECRETS:
		var req payload.ListSecrets
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode list_secrets payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: listing secrets namespace=%q", req.Namespace)
		names, err := nrt.ListSecrets(ctx, req.Filters)

		return marshalOr(names, err)

	case workerpb.CommandType_COMMAND_TYPE_DELETE_SECRET:
		var req payload.Name
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode delete_secret payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: deleting secret %q namespace=%q", req.Name, req.Namespace)

		if err := nrt.DeleteSecret(ctx, req.Name); err != nil {
			return nil, fmt.Errorf("delete secret %q: %w", req.Name, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_SECRET_EXISTS:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode secret_exists payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: checking secret existence %q namespace=%q", req.NameOrID, req.Namespace)
		exists, err := nrt.SecretExists(ctx, req.NameOrID)

		return marshalOr(exists, err)

	// ── Volumes ───────────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_DELETE_VOLUME:
		var req payload.Name
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode delete_volume payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: deleting volume %q namespace=%q", req.Name, req.Namespace)

		if err := nrt.DeleteVolume(ctx, req.Name); err != nil {
			return nil, fmt.Errorf("delete volume %q: %w", req.Name, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_VOLUME_EXISTS:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode volume_exists payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: checking volume existence %q namespace=%q", req.NameOrID, req.Namespace)
		exists, err := nrt.VolumeExists(ctx, req.NameOrID)

		return marshalOr(exists, err)

	// ── Containers ────────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_INSPECT_CONTAINER:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode inspect_container payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: inspecting container %q namespace=%q", req.NameOrID, req.Namespace)
		c, err := nrt.InspectContainer(ctx, req.NameOrID)

		return marshalOr(c, err)

	case workerpb.CommandType_COMMAND_TYPE_CONTAINER_EXISTS:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode container_exists payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: checking container existence %q namespace=%q", req.NameOrID, req.Namespace)
		exists, err := nrt.ContainerExists(ctx, req.NameOrID)

		return marshalOr(exists, err)

	case workerpb.CommandType_COMMAND_TYPE_CONTAINER_LOGS:
		var req payload.NameOrID
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode container_logs payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.DebugfCtx(ctx, "worker: fetching logs for container %q namespace=%q", req.NameOrID, req.Namespace)

		return nil, nrt.ContainerLogs(ctx, req.NameOrID)

	case workerpb.CommandType_COMMAND_TYPE_EXEC_IN_CONTAINER:
		var req payload.ExecInContainer
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode exec_in_container payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: exec in container %q pod=%q namespace=%q command=%v",
			req.ContainerName, req.PodName, req.Namespace, req.Command)

		out, err := nrt.ExecInContainerWithCmd(ctx, req.PodName, req.ContainerName, req.Command)

		return marshalOr(out, err)

	case workerpb.CommandType_COMMAND_TYPE_DOWNLOAD_MODEL:
		var req payload.DownloadModel
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode download_model payload: %w", err)
		}

		logger.InfofCtx(ctx, "worker: starting model download for %q", req.Model)

		containerID, err := helpers.StartModelDownloadContainer(ctx, req.Model, utils.GetModelsPath())
		if err != nil {
			return nil, fmt.Errorf("start model download for %q: %w", req.Model, err)
		}

		logger.InfofCtx(ctx, "worker: model download container started id=%q model=%q", containerID, req.Model)

		// Return the container ID so the control plane can check completion via
		// COMMAND_TYPE_CHECK_MODEL_DOWNLOAD.
		return marshalOr(containerID, nil)

	case workerpb.CommandType_COMMAND_TYPE_CHECK_MODEL_DOWNLOAD:
		var req payload.CheckModelDownload
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode check_model_download payload: %w", err)
		}

		if req.Abort {
			logger.InfofCtx(ctx, "worker: aborting model download container=%q", req.ContainerID)

			if err := helpers.AbortModelDownload(req.ContainerID); err != nil {
				return nil, fmt.Errorf("abort model download container=%q: %w", req.ContainerID, err)
			}

			return nil, nil
		}

		// Reply immediately: true once the container has exited successfully, false while
		// it is still running, an error if it failed. The control plane owns the polling loop.
		done, err := helpers.PollModelDownload(req.ContainerID)
		if err != nil {
			return nil, fmt.Errorf("poll model download container=%q: %w", req.ContainerID, err)
		}

		return marshalOr(done, nil)

	// ── Caddy proxy management ────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_PROXY_ROUTE:
		if pr == nil {
			return nil, fmt.Errorf("proxy route management not supported")
		}

		var req payload.ProxyRoute
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode proxy_route payload: %w", err)
		}

		logger.InfofCtx(ctx, "worker: managing proxy route op=%v id=%q upstream=%q", req.Op, req.ID, req.Upstream)

		route, err := pr.ManageProxyRoute(ctx, req.Op, payload.Route{
			ID:                     req.ID,
			Domain:                 req.Domain,
			PathPrefix:             req.PathPrefix,
			Upstream:               req.Upstream,
			Terminal:               req.Terminal,
			Type:                   req.Type,
			AllowedRules:           req.AllowedRules,
			ClientCertPath:         req.ClientCertPath,
			EncryptedClientKeyPath: req.EncryptedClientKeyPath,
			SecretFilePath:         req.SecretFilePath,
			TrustedCACertPath:      req.TrustedCACertPath,
			ServerName:             req.ServerName,
		})
		if err != nil {
			return nil, fmt.Errorf("proxy route op=%v id=%q: %w", req.Op, req.ID, err)
		}

		return marshalOr(route, nil)

	// ── HTTP proxy tunnel ──────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_HTTP_PROXY:
		var req payload.HTTPProxy
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode http_proxy payload: %w", err)
		}

		logger.DebugfCtx(ctx, "worker: http proxy %s %q", req.Method, req.TargetURL)

		result, err := httpproxy.Exec(ctx, req.Method, req.TargetURL, req.Headers, req.Body)
		if err != nil {
			return nil, fmt.Errorf("http proxy %s %q: %w", req.Method, req.TargetURL, err)
		}

		return marshalOr(*result, nil)

	// ── Network ───────────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_LIST_ROUTES:
		var req payload.ListRoutes
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode list_routes payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)
		logger.DebugfCtx(ctx, "worker: listing routes namespace=%q", req.Namespace)
		routes, err := nrt.ListRoutes(ctx, req.LabelSelector)

		return marshalOr(routes, err)

	// ── PVCs / System ─────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_DELETE_PVCS:
		var req payload.Name
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode delete_pvcs payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: deleting PVCs for %q namespace=%q", req.Name, req.Namespace)

		if err := nrt.DeletePVCs(ctx, req.Name); err != nil {
			return nil, fmt.Errorf("delete PVCs for %q: %w", req.Name, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_DELETE_SECRETS:
		var req payload.Name
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("decode delete_secrets payload: %w", err)
		}
		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: deleting secrets for %q namespace=%q", req.Name, req.Namespace)

		if err := nrt.DeleteSecrets(ctx, req.Name); err != nil {
			return nil, fmt.Errorf("delete secrets for %q: %w", req.Name, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_GET_SYSTEM_INFO:
		logger.DebugfCtx(ctx, "worker: getting system info")
		info, err := rt.GetSystemInfo(ctx)

		return marshalOr(info, err)

	case workerpb.CommandType_COMMAND_TYPE_FIND_FREE_SPYRE_CARDS:
		logger.DebugfCtx(ctx, "worker: finding free Spyre cards")
		cards, err := helpers.FindFreeSpyreCards(ctx)

		return marshalOr(cards, err)

	case workerpb.CommandType_COMMAND_TYPE_FIND_FREE_AMD_GPU_DEVICES:
		logger.DebugfCtx(ctx, "worker: finding free AMD GPU devices")
		devices, err := helpers.FindFreeAMDGPUDevices(ctx)

		return marshalOr(devices, err)

	case workerpb.CommandType_COMMAND_TYPE_GET_BASE_DIR:
		return marshalOr(utils.GetBaseDir(), nil)

	case workerpb.CommandType_COMMAND_TYPE_RUNTIME_TYPE:
		return marshalOr(rt.Type().String(), nil)

	// ── Helm ─────────────────────────────────────────────────────────────────

	case workerpb.CommandType_COMMAND_TYPE_HELM_INSTALL:
		var req payload.HelmInstall
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("helm install: decode payload: %w", err)
		}

		timeout := time.Duration(req.TimeoutSec) * time.Second
		if req.TimeoutSec == 0 {
			timeout = defaultHelmTimeout
		}

		chart, err := helmutil.UnmarshalChart(req.ChartFiles)
		if err != nil {
			return nil, fmt.Errorf("helm install: reconstruct chart for release %q: %w", req.Release, err)
		}

		logger.InfofCtx(ctx, "worker: helm install/upgrade release=%q namespace=%q timeout=%s",
			req.Release, req.Namespace, timeout)

		if len(req.NamespaceLabels) > 0 {
			if err := helmutil.EnsureNamespaceLabels(ctx, req.Namespace, req.NamespaceLabels); err != nil {
				return nil, fmt.Errorf("helm install/upgrade release=%q: %w", req.Release, err)
			}
		}

		if err := helmutil.InstallOrUpgrade(ctx, req.Release, req.Namespace, chart, req.Values, req.TemplateID, timeout); err != nil {
			return nil, fmt.Errorf("helm install/upgrade release=%q namespace=%q: %w", req.Release, req.Namespace, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_HELM_UNINSTALL:
		var req payload.HelmRelease
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("helm uninstall: decode payload: %w", err)
		}

		logger.InfofCtx(ctx, "worker: helm uninstall release=%q namespace=%q", req.Release, req.Namespace)

		if err := helmutil.UninstallRelease(ctx, req.Release, req.Namespace); err != nil {
			return nil, fmt.Errorf("helm uninstall release=%q namespace=%q: %w", req.Release, req.Namespace, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_HELM_GET_MANIFEST:
		var req payload.HelmRelease
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("helm_get_manifest: decode payload: %w", err)
		}

		logger.DebugfCtx(ctx, "worker: helm get manifest release=%q namespace=%q", req.Release, req.Namespace)

		manifest, err := helmutil.GetReleaseManifest(req.Namespace, req.Release)
		if err != nil {
			return nil, fmt.Errorf("helm get manifest release=%q namespace=%q: %w", req.Release, req.Namespace, err)
		}

		return marshalOr(payload.HelmManifest{Manifest: manifest}, nil)

	case workerpb.CommandType_COMMAND_TYPE_LIST_CRD:
		var req payload.ListCRD
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("list_crd: decode payload: %w", err)
		}

		scoped := rtInNamespace(rt, req.Namespace)

		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   req.Group,
			Version: req.Version,
			Kind:    req.Kind,
		})

		filters := map[string][]string{}
		if len(req.LabelKeys) > 0 {
			filters["label"] = req.LabelKeys
		}

		if req.Name != "" {
			filters["name"] = []string{req.Name}
		}

		logger.DebugfCtx(ctx, "worker: list CRD group=%q version=%q kind=%q namespace=%q",
			req.Group, req.Version, req.Kind, req.Namespace)

		resources, err := scoped.ListCRD(ctx, list, filters)
		if err != nil {
			return nil, err
		}

		wireItems := make([]payload.CRDResource, len(resources))
		for i, r := range resources {
			wireItems[i] = payload.CRDResource{Name: r.Name, Labels: r.Labels, Ready: r.Ready}
		}

		return marshalOr(wireItems, nil)

	case workerpb.CommandType_COMMAND_TYPE_DELETE_NAMESPACE:
		var req payload.DeleteNamespace
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("delete_namespace: decode payload: %w", err)
		}

		logger.InfofCtx(ctx, "worker: deleting namespace %q", req.Name)

		if err := rt.DeleteNamespace(ctx, req.Name); err != nil {
			return nil, fmt.Errorf("delete namespace %q: %w", req.Name, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_CREATE_SECRET:
		var req payload.CreateSecret
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("create_secret: decode payload: %w", err)
		}

		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: creating secret %q namespace=%q", req.Name, req.Namespace)

		if err := nrt.CreateSecret(ctx, req.Name, req.Data, req.Labels); err != nil {
			return nil, fmt.Errorf("create secret %q namespace=%q: %w", req.Name, req.Namespace, err)
		}

		return nil, nil

	case workerpb.CommandType_COMMAND_TYPE_UPDATE_SECRET:
		var req payload.UpdateSecret
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, fmt.Errorf("update_secret: decode payload: %w", err)
		}

		nrt := rtInNamespace(rt, req.Namespace)

		logger.InfofCtx(ctx, "worker: updating secret %q namespace=%q deployment=%q",
			req.Name, req.Namespace, req.DeploymentName)

		if err := nrt.UpdateSecret(ctx, req.Name, req.DeploymentName, req.Data); err != nil {
			return nil, fmt.Errorf("update secret %q namespace=%q: %w", req.Name, req.Namespace, err)
		}

		return nil, nil

	default:
		return nil, fmt.Errorf("unsupported command type: %s", cmd.GetType())
	}
}

// ─── helpers ──────────────────────────────────────────────────────────────────

// rtInNamespace returns the runtime scoped to ns.
// For an OpenShift worker it returns a shallow copy of the existing client with
// only Namespace swapped — no new k8s connections are made.
// For Podman, namespace is not a concept; the runtime is returned unchanged.
// An empty ns is treated as "no scoping needed" and returns rt unchanged.
func rtInNamespace(rt runtime.Runtime, ns string) runtime.Runtime {
	if ns == "" {
		return rt
	}

	if oc, ok := rt.(*openshiftRuntime.OpenshiftClient); ok {
		return oc.WithNamespace(ns)
	}

	// Podman and any other runtime: namespace is not applicable.
	return rt
}

// marshalOr marshals v to JSON, or propagates err if non-nil.
func marshalOr(v any, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}

	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal response: %w", err)
	}

	return data, nil
}

func okResult(commandID string, data []byte) *workerpb.CommandResult {
	return &workerpb.CommandResult{
		CommandId: commandID,
		Success:   true,
		Data:      data,
	}
}

func failResult(commandID string, err error) *workerpb.CommandResult {
	return &workerpb.CommandResult{
		CommandId: commandID,
		Success:   false,
		Error:     err.Error(),
	}
}
