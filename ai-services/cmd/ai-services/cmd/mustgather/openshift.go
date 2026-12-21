package mustgather

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/catalogns"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	openshiftRuntime "github.com/project-ai-services/ai-services/internal/pkg/runtime/openshift"
	"github.com/project-ai-services/ai-services/internal/pkg/utils/sanitize"
	workercommon "github.com/project-ai-services/ai-services/internal/pkg/worker/common"
	workerConstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// openshiftGatherer collects must-gather data from an OpenShift cluster via the
// Kubernetes API (client-go / controller-runtime).
//
// Two namespace scopes are in play:
//   - catalogNS ("ai-services")           — where the catalog backend/db/UI live.
//   - appNamespaces                        — one per application, derived from the
//     app UUID via the catalog API as "ai-services-<first 8 chars of UUID>".
//
// checkCatalogInstalled uses the catalog client (catalogNS). All other catalog
// artifact collection also targets catalogNS.
type openshiftGatherer struct {
	sanitizer *sanitize.SecretSanitizer
}

func newOpenshiftGatherer() *openshiftGatherer {
	return &openshiftGatherer{sanitizer: sanitize.NewSecretSanitizer()}
}

// ── entry point ───────────────────────────────────────────────────────────────

// gather creates a timestamped output directory and runs every collection step.
//
// Collection is split into two tiers:
//   - Catalog-dependent: catalog pods, app pods, catalog credentials — skipped
//     when no catalog pods exist in the catalog namespace.
//   - Always-on: system info, K8s secrets, services/routes, PVCs, events —
//     collected from every discovered app namespace (and the catalog namespace).
func (g *openshiftGatherer) gather(ctx context.Context, opts gatherOptions) (string, error) {
	logger.InfolnCtx(ctx, "Starting must-gather for OpenShift runtime…")

	// catalogCl is scoped to the catalog namespace defined by catalogns.Get().
	catalogCl, err := openshiftRuntime.NewOpenshiftClientWithNamespace(catalogns.Get())
	if err != nil {
		return "", fmt.Errorf("failed to connect to OpenShift cluster: %w", err)
	}

	outDir, err := createOutputDir(opts.outputDir)
	if err != nil {
		return "", err
	}

	logger.InfofCtx(ctx, "Output directory: %s\n", outDir)
	logger.InfofCtx(ctx, "Catalog namespace: %s\n", catalogns.Get())

	catalogInstalled, err := checkCatalogInstalled(ctx, catalogCl)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to check catalog installation: %v\n", err)
	}

	var appNamespaces []string
	if catalogInstalled {
		appNamespaces = g.collectCatalogInstalled(ctx, catalogCl, outDir, opts.applicationName)
	} else {
		appNamespaces = g.collectWorkerOnly(ctx, catalogCl, outDir, opts.applicationName)
	}

	// The shared models are collected into models/.
	g.collectModelsArtifacts(ctx, outDir)

	// System info is collected from the cluster.
	g.collectSystemInfo(ctx, catalogCl, outDir)

	// Always collected from every application namespace — each written into applications/<ns>/.
	g.collectAppNamespaceArtifacts(ctx, outDir, appNamespaces)

	return outDir, nil
}

func (g *openshiftGatherer) collectCatalogInstalled(ctx context.Context, catalogCl *openshiftRuntime.OpenshiftClient, outDir, appName string) []string {
	g.collectCatalogArtifacts(ctx, catalogCl, outDir)

	isLocalWorker, err := workercommon.IsOpenShiftLocalWorker(ctx, catalogCl)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to check local worker: %v\n", err)

		return nil
	}
	if isLocalWorker {
		g.collectWorkerArtifacts(ctx, catalogCl, outDir)

		return collectApplicationPods(ctx, g, outDir, appName, workerConstants.LocalWorkerName)
	}

	return nil
}

func (g *openshiftGatherer) collectWorkerOnly(ctx context.Context, catalogCl *openshiftRuntime.OpenshiftClient, outDir, appName string) []string {
	logger.InfolnCtx(ctx, "No catalog pods found in namespace "+catalogns.Get()+". Collecting worker and application pods...")
	g.collectWorkerArtifacts(ctx, catalogCl, outDir)

	workerName, err := workercommon.ResolveWorkerName(ctx, catalogCl)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to resolve worker name: %v\n", err)

		return nil
	}

	return collectApplicationPods(ctx, g, outDir, appName, workerName)
}

func (g *openshiftGatherer) collectAppNamespaceArtifacts(ctx context.Context, outDir string, appNamespaces []string) {
	for _, ns := range appNamespaces {
		appCl, err := openshiftRuntime.NewOpenshiftClientWithNamespace(ns)
		if err != nil {
			logger.WarningfCtx(ctx, "Failed to create client for app namespace %q: %v\n", ns, err)

			continue
		}

		appNSDir := filepath.Join(outDir, "applications", ns)
		g.collectEventInfo(ctx, appCl, "events.json", appNSDir)
		g.collectSecretInfo(ctx, appCl, "secrets.json", appNSDir)
		g.collectNetworkInfo(ctx, appCl, "services.json", "routes.json", appNSDir)
		g.collectVolumeInfo(ctx, appCl, "pvcs.json", appNSDir)
		g.collectInferenceServiceInfo(ctx, appCl, appNSDir)
	}
}

// collectModelsArtifacts collects pods (inspect + logs), events, secrets, network, PVCs and
// InferenceServices from the shared models namespace into models/.
func (g *openshiftGatherer) collectModelsArtifacts(ctx context.Context, outDir string) {
	ns := catalogConstants.CatalogModelsNamespace
	logger.InfofCtx(ctx, "Collecting models namespace artifacts (%s)…\n", ns)

	rt, err := openshiftRuntime.NewOpenshiftClientWithNamespace(ns)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to create client for models namespace %q: %v\n", ns, err)

		return
	}

	pods, err := rt.ListPods(ctx, nil)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list pods in models namespace %q: %v\n", ns, err)

		return
	}

	modelsDir := filepath.Join(outDir, "models")
	// collectPod creates the pod directory (and parents) itself.
	podsDir := filepath.Join(modelsDir, "pods")
	for _, pod := range pods {
		g.collectPod(ctx, podsDir, pod.Name, ns)
	}

	g.collectEventInfo(ctx, rt, "events.json", modelsDir)
	g.collectSecretInfo(ctx, rt, "secrets.json", modelsDir)
	g.collectNetworkInfo(ctx, rt, "services.json", "routes.json", modelsDir)
	g.collectVolumeInfo(ctx, rt, "pvcs.json", modelsDir)
	g.collectInferenceServiceInfo(ctx, rt, modelsDir)
}

// ── catalog artifact collection ───────────────────────────────────────────────

// collectCatalogArtifacts collects catalog pods (inspect + logs), secrets, PVCs, and the local catalog-credentials.json.
func (g *openshiftGatherer) collectCatalogArtifacts(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, outDir string) {
	logger.InfolnCtx(ctx, "Collecting catalog artifacts…")

	catDir := filepath.Join(outDir, "catalog")
	if err := os.MkdirAll(catDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create catalog directory: %v\n", err)

		return
	}

	g.collectPodsByTemplate(ctx, rt, catDir, catalogConstants.CatalogAppTemplate)
	g.collectSecretInfo(ctx, rt, "secrets.json", catDir)
	g.collectVolumeInfo(ctx, rt, "pvcs.json", catDir)
	collectCatalogCredentials(ctx, g.sanitizer, catDir)
}

// collectWorkerArtifacts gathers data for the worker infrastructure (into worker/pods/, worker/secrets, worker/volumes).
func (g *openshiftGatherer) collectWorkerArtifacts(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, outDir string) {
	logger.InfolnCtx(ctx, "Collecting worker artifacts…")

	workerDir := filepath.Join(outDir, "worker")
	if err := os.MkdirAll(workerDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create worker directory: %v\n", err)

		return
	}

	g.collectPodsByTemplate(ctx, rt, workerDir, workerConstants.WorkerAppTemplate)
	g.collectSecretInfo(ctx, rt, "secrets.json", workerDir)
	g.collectVolumeInfo(ctx, rt, "pvcs.json", workerDir)
}

// collectPodsByTemplate lists all pods belonging to a given template in the namespace
// and collects inspect + logs for each.
func (g *openshiftGatherer) collectPodsByTemplate(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, targetDir, templateName string) {
	pods, err := rt.ListPods(ctx, map[string][]string{
		"label": {fmt.Sprintf("%s=%s", constants.ApplicationTemplateKey, templateName)},
	})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list %s pods: %v\n", templateName, err)

		return
	}

	if len(pods) == 0 {
		return
	}

	podsDir := filepath.Join(targetDir, "pods")
	if err := os.MkdirAll(podsDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create %s pods directory: %v\n", templateName, err)

		return
	}

	for _, pod := range pods {
		g.collectPod(ctx, podsDir, pod.Name, catalogns.Get())
	}
}

// ── per-pod collection ────────────────────────────────────────────────────────

// collectPod collects the pod manifest (as JSON) and logs for every container.
func (g *openshiftGatherer) collectPod(ctx context.Context, podsDir, podName, namespace string) {
	if namespace == "" {
		logger.WarningfCtx(ctx, "Cannot collect pod %q: namespace is empty (app UUID may be invalid)\n", podName)

		return
	}

	rt, err := openshiftRuntime.NewOpenshiftClientWithNamespace(namespace)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to create client for namespace %q (pod %q): %v\n", namespace, podName, err)

		return
	}

	podDir := filepath.Join(podsDir, podName)
	if err := os.MkdirAll(podDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create directory for pod %q: %v\n", podName, err)

		return
	}

	g.collectPodInspect(ctx, rt, podDir, podName)
	g.collectContainersForPod(ctx, rt, podDir, podName)
}

// collectPodInspect fetches the full pod object and writes it as sanitized JSON.
func (g *openshiftGatherer) collectPodInspect(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, podDir, podName string) {
	pod, err := rt.KubeClient.CoreV1().Pods(rt.Namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to inspect pod %q: %v\n", podName, err)

		return
	}

	raw, err := json.Marshal(pod)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to marshal pod %q: %v\n", podName, err)

		return
	}

	writeFile(ctx, podDir, "inspect.json", g.sanitizer.SanitizeJSON(raw))
}

// collectContainersForPod writes a per-container inspect JSON and log file for
// every container in the pod (init containers excluded).
func (g *openshiftGatherer) collectContainersForPod(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, podDir, podName string) {
	pod, err := rt.KubeClient.CoreV1().Pods(rt.Namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to get containers for pod %q: %v\n", podName, err)

		return
	}

	for i := range pod.Spec.Containers {
		name := pod.Spec.Containers[i].Name
		g.collectContainerInspect(ctx, pod, podDir, name)
		g.collectContainerLogs(ctx, rt, podDir, podName, name)
	}
}

// collectContainerInspect writes the container spec + status slice for one
// container as sanitized JSON under podDir/inspect/<name>.json.
func (g *openshiftGatherer) collectContainerInspect(ctx context.Context, pod *corev1.Pod, podDir, containerName string) {
	// Gather the matching ContainerStatus (may not exist if pod never started).
	var cs *corev1.ContainerStatus
	for i := range pod.Status.ContainerStatuses {
		if pod.Status.ContainerStatuses[i].Name == containerName {
			cs = &pod.Status.ContainerStatuses[i]

			break
		}
	}

	payload := map[string]any{
		"spec":   findContainerSpec(pod, containerName),
		"status": cs,
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to marshal inspect for container %q: %v\n", containerName, err)

		return
	}

	inspectDir := filepath.Join(podDir, "inspect")
	if err := os.MkdirAll(inspectDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create inspect directory: %v\n", err)

		return
	}

	writeFile(ctx, inspectDir, containerName+".json", g.sanitizer.SanitizeJSON(raw))
}

// collectContainerLogs fetches the last maxLogLines lines from containerName
// inside podName and writes them to podDir/logs/<containerName>.log.
func (g *openshiftGatherer) collectContainerLogs(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, podDir, podName, containerName string) {
	logsDir := filepath.Join(podDir, "logs")
	if err := os.MkdirAll(logsDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create logs directory: %v\n", err)

		return
	}

	tail := int64(maxLogLines)
	raw, err := rt.KubeClient.CoreV1().Pods(rt.Namespace).GetLogs(podName, &corev1.PodLogOptions{
		Container: containerName,
		TailLines: &tail,
	}).DoRaw(ctx)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to get logs for container %q in pod %q: %v\n", containerName, podName, err)

		return
	}

	writeFile(ctx, logsDir, containerName+".log", g.sanitizer.SanitizeText(raw))
}

// findContainerSpec returns the ContainerSpec for containerName from a pod, or nil.
func findContainerSpec(pod *corev1.Pod, containerName string) *corev1.Container {
	for i := range pod.Spec.Containers {
		if pod.Spec.Containers[i].Name == containerName {
			return &pod.Spec.Containers[i]
		}
	}

	return nil
}

// ── system info ───────────────────────────────────────────────────────────────

// collectSystemInfo writes cluster server version and node list.
func (g *openshiftGatherer) collectSystemInfo(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, outDir string) {
	logger.InfolnCtx(ctx, "Collecting system information…")

	sysDir := filepath.Join(outDir, "system")
	if err := os.MkdirAll(sysDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create system directory: %v\n", err)

		return
	}

	// AI Services version.
	writeFile(ctx, sysDir, "version.txt", []byte(aiServicesVersionString()))

	// Cluster server version.
	ver, err := rt.KubeClient.Discovery().ServerVersion()
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to get server version: %v\n", err)
	} else {
		raw, _ := json.Marshal(ver)
		writeFile(ctx, sysDir, "version.json", g.sanitizer.SanitizeJSON(raw))
	}

	// Node list.
	nodes, err := rt.KubeClient.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list nodes: %v\n", err)
	} else {
		raw, _ := json.Marshal(nodes)
		writeFile(ctx, sysDir, "nodes.json", g.sanitizer.SanitizeJSON(raw))
	}
}

// ── events ────────────────────────────────────────────────────────────────────

// collectEventInfo writes all Kubernetes Events from rt's namespace to
// events/<filename>. Call with a namespace-prefixed filename to avoid
// overwriting when iterating over multiple app namespaces.
func (g *openshiftGatherer) collectEventInfo(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, filename, outDir string) {
	logger.InfolnCtx(ctx, "Collecting events…")

	eventsDir := filepath.Join(outDir, "events")
	if err := os.MkdirAll(eventsDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create events directory: %v\n", err)

		return
	}

	events, err := rt.KubeClient.CoreV1().Events(rt.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list events in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	raw, err := json.Marshal(events)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to marshal events in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	writeFile(ctx, eventsDir, filename, g.sanitizer.SanitizeJSON(raw))
}

// ── secrets ───────────────────────────────────────────────────────────────────

// collectSecretInfo lists all K8s Secrets from rt's namespace and writes them
// to secrets/<filename>. The data and stringData fields are stripped entirely
// before writing, only metadata (name, type, labels, annotations,
// creationTimestamp) is kept.
func (g *openshiftGatherer) collectSecretInfo(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, filename, outDir string) {
	logger.InfolnCtx(ctx, "Collecting secret metadata…")

	secDir := filepath.Join(outDir, "secrets")
	if err := os.MkdirAll(secDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create secrets directory: %v\n", err)

		return
	}

	secrets, err := rt.KubeClient.CoreV1().Secrets(rt.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list secrets in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	// Strip secret values before marshalling — never expose base64-encoded data.
	for i := range secrets.Items {
		secrets.Items[i].Data = nil
		secrets.Items[i].StringData = nil
	}

	raw, err := json.Marshal(secrets)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to marshal secrets in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	writeFile(ctx, secDir, filename, g.sanitizer.SanitizeJSON(raw))
}

// ── network ───────────────────────────────────────────────────────────────────

// collectNetworkInfo writes K8s Services and OpenShift Routes from rt's
// namespace to network/<servicesFile> and network/<routesFile>. Call with
// namespace-prefixed filenames to avoid overwriting when iterating over
// multiple app namespaces.
func (g *openshiftGatherer) collectNetworkInfo(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, servicesFile, routesFile, outDir string) {
	logger.InfolnCtx(ctx, "Collecting network information…")

	netDir := filepath.Join(outDir, "network")
	if err := os.MkdirAll(netDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create network directory: %v\n", err)

		return
	}

	// Services.
	svcs, err := rt.KubeClient.CoreV1().Services(rt.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list services in namespace %q: %v\n", rt.Namespace, err)
	} else {
		raw, _ := json.Marshal(svcs)
		writeFile(ctx, netDir, servicesFile, g.sanitizer.SanitizeJSON(raw))
	}

	// OpenShift Routes.
	routes, err := rt.RouteClient.RouteV1().Routes(rt.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list routes in namespace %q: %v\n", rt.Namespace, err)
	} else {
		raw, _ := json.Marshal(routes)
		writeFile(ctx, netDir, routesFile, g.sanitizer.SanitizeJSON(raw))
	}
}

// ── inference services ────────────────────────────────────────────────────────

// collectInferenceServiceInfo lists all KServe InferenceService CRs from the
// application namespace and writes them as sanitized JSON to
// inference-services/inference-services.json.
func (g *openshiftGatherer) collectInferenceServiceInfo(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, outDir string) {
	logger.InfolnCtx(ctx, "Collecting InferenceService resources…")

	isvcList := &unstructured.UnstructuredList{}
	isvcList.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "serving.kserve.io",
		Version: "v1beta1",
		Kind:    "InferenceServiceList",
	})

	if err := rt.Client.List(ctx, isvcList, client.InNamespace(rt.Namespace)); err != nil {
		logger.WarningfCtx(ctx, "Failed to list InferenceServices in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	if len(isvcList.Items) == 0 {
		logger.InfofCtx(ctx, "No InferenceServices found in namespace %q\n", rt.Namespace)

		return
	}

	isvcDir := filepath.Join(outDir, "inference-services")
	if err := os.MkdirAll(isvcDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create inference-services directory: %v\n", err)

		return
	}

	raw, err := json.Marshal(isvcList)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to marshal InferenceServices in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	writeFile(ctx, isvcDir, rt.Namespace+"-inference-services.json", g.sanitizer.SanitizeJSON(raw))
}

// ── volumes ───────────────────────────────────────────────────────────────────

// collectVolumeInfo writes all PersistentVolumeClaims from rt's namespace to
// volumes/<filename>.
func (g *openshiftGatherer) collectVolumeInfo(ctx context.Context, rt *openshiftRuntime.OpenshiftClient, filename, outDir string) {
	logger.InfolnCtx(ctx, "Collecting volume information…")

	volDir := filepath.Join(outDir, "volumes")
	if err := os.MkdirAll(volDir, dirPerm); err != nil {
		logger.WarningfCtx(ctx, "Failed to create volumes directory: %v\n", err)

		return
	}

	pvcs, err := rt.KubeClient.CoreV1().PersistentVolumeClaims(rt.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to list PVCs in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	raw, err := json.Marshal(pvcs)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to marshal PVCs in namespace %q: %v\n", rt.Namespace, err)

		return
	}

	writeFile(ctx, volDir, filename, g.sanitizer.SanitizeJSON(raw))
}
