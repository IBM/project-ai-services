package utils

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

// Deletion polling settings; variables so that tests can shorten them.
var (
	deletionPollInterval = 5 * time.Second
	deletionMaxAttempts  = 12
)

// FetchApplications retrieves either all applications or a specific application by name.
// If appName is empty, it fetches all applications. Otherwise, it fetches the specified application.
func FetchApplications(ctx context.Context, appClient *catalogClient.ApplicationClient, appName string) ([]catalogTypes.Application, error) {
	if appName == "" {
		// Fetch all applications when no specific name is provided
		applicationList, err := GetAllApps(ctx, appClient)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch all applications: %w", err)
		}

		return applicationList, nil
	}

	// Fetch specific application by name
	application, err := GetAppByName(ctx, appClient, appName)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch application '%s': %w", appName, err)
	}

	return []catalogTypes.Application{*application}, nil
}

// PS table column indices (shared across normal and wide output).
const (
	PSColResourceName = 0
	PSColWorker       = 1
	PSColRuntime      = 2
)

// psTableHeaders returns the PS table headers based on output format.
func psTableHeaders(resourceHeader string, outputWide bool) []string {
	if outputWide {
		return []string{resourceHeader, "WORKER", "RUNTIME", "NAMESPACE", "POD ID", "POD NAME", "STATUS", "CREATED", "CONTAINERS"}
	}

	return []string{resourceHeader, "WORKER", "RUNTIME", "NAMESPACE", "POD NAME", "STATUS"}
}

// SetPSTableHeaders sets the table headers and collapse indices based on output format.
func SetPSTableHeaders(printer *utils.Printer, resourceHeader string, outputWide bool) {
	printer.SetHeaders(psTableHeaders(resourceHeader, outputWide)...)
	printer.SetCollapseIndices(PSColResourceName, PSColWorker, PSColRuntime)
}

// WithInstanceName inserts the INSTANCE NAME cell right after POD NAME in an application PS header or row.
func WithInstanceName(cells []string, instanceName string, outputWide bool) []string {
	return slices.Insert(cells, slices.Index(psTableHeaders("", outputWide), "POD NAME")+1, instanceName)
}

// SetApplicationPSTableHeaders sets the headers of the application PS table: the common PS columns
// plus INSTANCE NAME after POD NAME, filled for component pods (models, opensearch, ...).
func SetApplicationPSTableHeaders(printer *utils.Printer, outputWide bool) {
	printer.SetHeaders(WithInstanceName(psTableHeaders("APPLICATION NAME", outputWide), "INSTANCE NAME", outputWide)...)
	printer.SetCollapseIndices(PSColResourceName, PSColWorker, PSColRuntime)
}

const (
	emptyValue         = "-"
	maxPodIDDisplayLen = 12
)

// BuildEmptyPSRow builds a single placeholder row with '-' for a resource that has no pods.
func BuildEmptyPSRow(resourceName, workerName, namespace, runtimeType, status string, wideOutput bool) []string {
	st := cmp.Or(status, emptyValue)
	worker := cmp.Or(workerName, emptyValue)
	runtime := cmp.Or(runtimeType, emptyValue)
	ns := cmp.Or(namespace, emptyValue)

	if wideOutput {
		return []string{resourceName, worker, runtime, ns, emptyValue, emptyValue, st, emptyValue, emptyValue}
	}

	return []string{resourceName, worker, runtime, ns, emptyValue, st}
}

// BuildPSRows builds table rows for a PS response (one per pod, or a single placeholder row if pods is empty).
func BuildPSRows(resourceName, workerName, namespace, runtimeType, fallbackStatus string, pods []catalogTypes.Pod, wideOutput bool) [][]string {
	if len(pods) == 0 {
		return [][]string{BuildEmptyPSRow(resourceName, workerName, namespace, runtimeType, fallbackStatus, wideOutput)}
	}

	rows := make([][]string, 0, len(pods))
	for _, pod := range pods {
		rows = append(rows, BuildPodRowFromAPI(resourceName, workerName, namespace, runtimeType, pod, wideOutput))
	}

	return rows
}

// BuildPodRowFromAPI builds a table row from API response data.
func BuildPodRowFromAPI(appName, workerName, namespace, runtimeType string, pod catalogTypes.Pod, wideOutput bool) []string {
	status := cmp.Or(getPodStatusFromAPI(pod), emptyValue)
	worker := cmp.Or(workerName, emptyValue)
	runtime := cmp.Or(runtimeType, emptyValue)
	ns := cmp.Or(pod.Namespace, namespace, emptyValue)
	podName := cmp.Or(pod.PodName, emptyValue)

	// If wide option flag is not set, return normal columns only
	if !wideOutput {
		return []string{appName, worker, runtime, ns, podName, status}
	}

	containerNames := getContainerNamesFromAPI(pod)
	containers := emptyValue
	if len(containerNames) > 0 {
		containers = strings.Join(containerNames, ", ")
	}

	podID := pod.PodID
	if len(podID) > maxPodIDDisplayLen {
		podID = podID[:maxPodIDDisplayLen]
	}
	podID = cmp.Or(podID, emptyValue)

	// Parse the Created string and convert to TimeAgo format
	created := emptyValue
	if pod.Created != "" {
		parsedTime, err := time.Parse(catalogConstants.RFC3339WithTimezone, pod.Created)
		if err == nil {
			created = utils.TimeAgo(parsedTime)
		} else {
			created = pod.Created
		}
	}

	return []string{
		appName,
		worker,
		runtime,
		ns,
		podID,
		podName,
		status,
		created,
		containers,
	}
}

// getPodStatusFromAPI determines the pod status from API response.
func getPodStatusFromAPI(pod catalogTypes.Pod) string {
	status := string(pod.Status)

	// If the pod is running, check if it's healthy
	if strings.ToLower(status) == "running" {
		if pod.Healthy {
			status += fmt.Sprintf(" (%s)", constants.Ready)
		} else {
			status += fmt.Sprintf(" (%s)", constants.NotReady)
		}
	}

	return status
}

// getContainerNamesFromAPI extracts container names with their status from API response.
func getContainerNamesFromAPI(pod catalogTypes.Pod) []string {
	containerNames := make([]string, 0, len(pod.Containers))
	for _, container := range pod.Containers {
		health := constants.NotReady
		if container.Healthy {
			health = constants.Ready
		}
		containerNames = append(containerNames, fmt.Sprintf("%s (%s)", container.Name, health))
	}

	return containerNames
}

func GetPodsFromApplicationsPS(ctx context.Context, appName string) ([]types.Pod, error) {
	var pods []types.Pod //nolint: prealloc
	appClient, err := catalogClient.NewApplicationClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create application client: %w", err)
	}

	app, err := GetAppByName(ctx, appClient, appName)
	if err != nil {
		return nil, err
	}

	psResp, err := appClient.GetApplicationPS(ctx, app.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch application: %w", err)
	}

	// add components to the list of pods
	for _, resp := range psResp.Components {
		pod := types.Pod{
			ID:   resp.PodName,
			Name: resp.PodName,
		}
		pods = append(pods, pod)
	}

	// add services to the list of pods
	for _, resp := range psResp.Services {
		pod := types.Pod{
			ID:   resp.PodName,
			Name: resp.PodName,
		}
		pods = append(pods, pod)
	}

	return pods, nil
}

// ConfirmUninstall prompts the user to confirm uninstall and logs pods to be deleted.
func ConfirmUninstall(ctx context.Context, pods []types.Pod, autoYes bool) (bool, error) {
	if autoYes {
		return true, nil
	}

	// Print pods to be deleted
	logger.InfofCtx(ctx, "Below are the list of pods to be deleted")
	for _, pod := range pods {
		logger.InfofCtx(ctx, "\t-> %s\n", pod.Name)
	}

	// Confirm Uninstall
	confirmed, err := utils.ConfirmAction("\nDo you want to continue?")
	if err != nil {
		return false, fmt.Errorf("failed to get confirmation: %w", err)
	}

	if !confirmed {
		logger.InfolnCtx(ctx, "Uninstall cancelled")

		return false, nil
	}

	return true, nil
}

// ResourceFetcher fetches a resource from the catalog. A nil error means the resource still exists.
// The fetcher is also the place to report progress (log or spinner update) on each poll.
type ResourceFetcher func(ctx context.Context) error

// WaitForDeletion polls the resource until the catalog reports it as not found (HTTP 404).
// The kind (e.g. "Application", "Model") is used in error messages.
func WaitForDeletion(ctx context.Context, kind string, fetch ResourceFetcher) error {
	timer := time.NewTimer(deletionPollInterval)
	defer timer.Stop()

	for range deletionMaxAttempts {
		if err := fetch(ctx); err != nil {
			// Not found (HTTP 404) means the resource is successfully deleted.
			var httpErr *catalogClient.HTTPError
			if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
				return nil
			}

			return fmt.Errorf("failed to fetch %s: %w", strings.ToLower(kind), err)
		}

		// Resource still exists, wait before next poll, but honour context cancellation.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			timer.Reset(deletionPollInterval)
		}
	}

	return fmt.Errorf("timeout waiting for %s deletion after %v", strings.ToLower(kind), time.Duration(deletionMaxAttempts)*deletionPollInterval)
}

// PollOptions configures PollUntil.
type PollOptions struct {
	// Interval is the wait between two checks. The first check runs after one Interval.
	Interval time.Duration
	// Timeout is the total time to wait before giving up.
	Timeout time.Duration
	// Name describes what is awaited (e.g. "model 'granite'"); used in the timeout error.
	Name string
}

// PollCheck is called on every tick. It returns done=true once the awaited state is reached.
// A non-nil error aborts polling and is returned as is; return (false, nil) to keep polling,
// e.g. to tolerate a transient failure. It is also the place to report progress on each poll.
type PollCheck func(ctx context.Context) (done bool, err error)

// PollUntil calls check every opts.Interval until it reports done, returns an error,
// the context is cancelled (ctx.Err() is returned) or opts.Timeout elapses.
func PollUntil(ctx context.Context, opts PollOptions, check PollCheck) error {
	ticker := time.NewTicker(opts.Interval)
	defer ticker.Stop()

	timeout := time.NewTimer(opts.Timeout)
	defer timeout.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return fmt.Errorf("timeout waiting for %s to be ready", opts.Name)
		case <-ticker.C:
			done, err := check(ctx)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		}
	}
}
