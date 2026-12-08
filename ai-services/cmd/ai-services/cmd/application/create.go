package application

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	catalogUtils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/appcreate"
	appFlags "github.com/project-ai-services/ai-services/internal/pkg/cli/constants/application"
	cliutils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

const (
	// Polling configuration.
	pollInterval = 20 * time.Second
	// pollTimeout covers the whole create: model downloads (which run while the application
	// is in the Downloading state) followed by the deployment itself (Deploying state).
	// It must be at least the sum of both phase limits, otherwise a slow download could
	// leave the CLI giving up while the server is still deploying.
	pollTimeout = constants.ModelDownloadTimeout + constants.AppDeployTimeout
)

// Variables for flags placeholder.
var (
	// common flags.
	templateName string
	rawArgParams []string
	argParams    map[string]string
	rawArgModels []string
	workerName   string
)

var createCmd = &cobra.Command{
	Use:   "create [name]",
	Short: "Deploys an application",
	Long: `Deploys an application with the provided application name based on the template

Arguments:
  [name] : Application name (required)
`,
	Example: createExample(),
	Args:    cobra.ExactArgs(1),
	PreRunE: func(cmd *cobra.Command, args []string) error {
		if err := parseParamsFlag(); err != nil {
			return err
		}

		if err := validateModelFlag(); err != nil {
			return err
		}

		appName := args[0]

		return utils.VerifyAppName(appName)
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		appName := args[0]
		ctx := cmd.Context()

		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		return createApp(ctx, appName)
	},
}

func createExample() string {
	return `  # Deploy using the local worker, with the models the template recommends
  ai-services application create rag --template rag

  # Deploy to a specific remote worker
  ai-services application create rag --template rag --worker node-1

  # Deploy a new model from the catalog for a component type
  ai-services application create rag --template rag --model llm=ibm-granite/granite-4.1-8b-fp8

  # Reuse a registered model by its name; a remote model is attached as a connector
  ai-services application create rag --template rag --model llm=my-granite --model reranker=my-reranker

  # Deploy in CPU mode: the provider is chosen with --params, and each model is the provider's default
  ai-services application create rag --template rag --params reranker.vllm-cpu=true,llm.vllm-cpu=true

  # Choose the provider with --params and the model with --model
  ai-services application create rag --template rag --params llm.vllm-cpu=true --model llm=ibm-granite/granite-4.1-8b-fp8`
}

func init() {
	initCreateCommonFlags()
}

func initCreateCommonFlags() {
	createCmd.Flags().StringVarP(&templateName, appFlags.Create.Template, "t", "", "Application template to use (required)")
	_ = createCmd.MarkFlagRequired(appFlags.Create.Template)

	createCmd.Flags().StringVar(&workerName, appFlags.Create.WorkerName, workerconstants.LocalWorkerName,
		"Name of a connected remote worker to deploy to.\n"+
			fmt.Sprintf("Defaults to %q (local deployment).\n", workerconstants.LocalWorkerName)+
			"Example: --worker node-1\n")

	createCmd.Flags().StringSliceVar(
		&rawArgParams,
		appFlags.Create.Params,
		[]string{},
		"Inline parameters to configure the application.\n\n"+
			"Format:\n"+
			"- Comma-separated key=value pairs\n"+
			"- Example: --params key1=value1,key2=value2\n\n"+
			"- Use \"ai-services application templates\" to view the list of supported parameters\n",
	)

	createCmd.Flags().StringSliceVar(
		&rawArgModels,
		appFlags.Create.Model,
		[]string{},
		"Model to use for a component type of the application. Repeatable or comma-separated.\n\n"+
			"Format: --model <component_type>=<model>\n"+
			"- Example: --model llm=ibm-granite/granite-4.1-8b-fp8\n\n"+
			"<model> is looked up in this order:\n"+
			"- a catalog model ID: deploys that model anew\n"+
			"- the name of a registered model: reuses it; it must be running (local) or connected (remote).\n"+
			"  A remote model is attached as a connector\n\n"+
			"The provider is chosen with --params, e.g. --params llm.vllm-cpu=true. Without --model, a component\n"+
			"type uses the model the template recommends for its provider, else the provider's default model.\n"+
			"A provider cannot be chosen for a registered model: it brings its own.\n"+
			"Use \"ai-services application templates models --template <template>\" to see the component types and their models.\n",
	)
}

// parseParamsFlag parses the --params flag into argParams.
// Params are validated against catalog API schemas.
func parseParamsFlag() error {
	if len(rawArgParams) == 0 {
		return nil
	}

	var err error
	argParams, err = utils.ParseKeyValues(rawArgParams)
	if err != nil {
		return fmt.Errorf("invalid format: %w", err)
	}

	return nil
}

// validateModelFlag validates the --model flag. It only checks the syntax; the models are
// resolved against the catalog when the application is created.
func validateModelFlag() error {
	_, err := appcreate.ParseModelFlags(rawArgModels)

	return err
}

func createApp(ctx context.Context, appName string) error {
	// 1. Initialize catalog client
	appClient, err := catalogClient.NewApplicationClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create application client: %w", err)
	}

	// 2. Check if application already exists
	if err := checkApplicationExists(ctx, appClient, appName); err != nil {
		return err
	}

	// 3. Build the catalog API payload
	built, err := buildCatalogPayload(ctx, appClient, appName)
	if err != nil {
		return err
	}

	// 4. Create application via catalog API
	logger.Infof("Creating application '%s' using template '%s'...\n", appName, templateName)
	var resp *catalogClient.CreateApplicationResponse
	err = utils.Retry(ctx, vars.RetryCount, vars.RetryInterval, nil, func() error {
		var createErr error
		resp, createErr = appClient.CreateApplication(ctx, built)

		return createErr
	})
	if err != nil {
		return fmt.Errorf("failed to create application after %d retries: %w", vars.RetryCount, err)
	}

	logger.Infof("Application creation initiated (ID: %s)\n", resp.ID)

	// 5. Poll for application status
	return pollApplicationStatus(ctx, appClient, appName, resp.ID)
}

// checkApplicationExists checks if an application with the given name already exists.
func checkApplicationExists(ctx context.Context, appClient *catalogClient.ApplicationClient, appName string) error {
	existingApp, err := cliutils.GetAppByName(ctx, appClient, appName)
	if err != nil && !strings.Contains(err.Error(), "not found") {
		return err
	}

	if existingApp != nil {
		return fmt.Errorf("application with name '%s' already exists", appName)
	}

	return nil
}

// buildCatalogPayload builds the catalog API payload for the given template.
// It uses CatalogSource so that custom bundle templates (not in the embedded catalog)
// are resolved via the catalog API.
func buildCatalogPayload(ctx context.Context, appClient *catalogClient.ApplicationClient, appName string) (*catalogClient.CreateApplicationRequest, error) {
	source, err := catalogClient.NewCatalogSource(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to initialise catalog source: %w", err)
	}

	// Resolve the target runtime once here so all downstream calls use the same value.
	deployRT, err := resolveDeployRuntimeType(ctx)
	if err != nil {
		return nil, err
	}

	modelClient, err := catalogClient.NewModelClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create model client: %w", err)
	}

	models, err := appcreate.ParseModelFlags(rawArgModels)
	if err != nil {
		return nil, err
	}

	builder := appcreate.NewBuilder(appClient, appcreate.NewModelResolver(modelClient), appcreate.Options{
		Runtime:    deployRT,
		WorkerName: workerName,
		Params:     argParams,
		Models:     models,
	})

	// Try architecture first; fall through to service on not-found.
	arch, err := source.LoadArchitecture(ctx, templateName)
	if err == nil {
		return builder.BuildArchitecture(ctx, arch, appName)
	}

	svc, err := source.LoadService(ctx, templateName)
	if err == nil {
		return builder.BuildService(ctx, svc.ID, appName)
	}

	return nil, fmt.Errorf("template '%s' not found as architecture or service", templateName)
}

// pollApplicationStatus polls the application status until it's ready or fails.
func pollApplicationStatus(ctx context.Context, appClient *catalogClient.ApplicationClient, appName, id string) error {
	logger.Infof("Waiting for application '%s' to be ready...\n", appName)

	opts := cliutils.PollOptions{
		Interval: pollInterval,
		Timeout:  pollTimeout,
		Name:     fmt.Sprintf("application '%s'", appName),
	}

	return cliutils.PollUntil(ctx, opts, func(ctx context.Context) (bool, error) {
		app, err := appClient.GetApplicationWithRefresh(ctx, id)
		if err != nil {
			// TODO: handle transient errors (e.g. network blips, 5xx responses) by retrying
			// instead of aborting the poll on the first failure.
			return false, fmt.Errorf("failed to get application status: %w", err)
		}

		return handleApplicationStatus(ctx, app, appName)
	})
}

// handleApplicationStatus handles the application status and returns (done, error).
func handleApplicationStatus(ctx context.Context, app *catalogTypes.Application, appName string) (bool, error) {
	switch app.Status {
	case "Running":
		logger.Infof("Application '%s' is ready!\n", appName)

		// Print next steps after successful deployment
		if err := printNextSteps(ctx, app); err != nil {
			logger.Warningf("Failed to display next steps: %v\n", err)
		}

		return true, nil

	case "Error":
		if app.Message != "" {
			return false, fmt.Errorf("application deployment failed: %s", app.Message)
		}

		return false, fmt.Errorf("application deployment failed")

	case "Downloading", "Deploying":
		// Still in progress, continue polling.
		logger.Infof("Deploying application: %s, Status: %s, Message: %s\n", appName, app.Status, app.Message)

		return false, nil

	case "Deleting":
		return false, fmt.Errorf("application is being deleted")

	default:
		logger.Infof("Status: %s\n", app.Status)

		return false, nil
	}
}

// printNextSteps prints the next steps for the deployed application.
func printNextSteps(ctx context.Context, app *catalogTypes.Application) error {
	appClient, err := catalogClient.NewApplicationClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create application client: %w", err)
	}

	// Get full application details with services
	application, err := appClient.GetApplication(ctx, app.ID)
	if err != nil {
		return fmt.Errorf("failed to get application: %w", err)
	}

	// Fetch pod/container status for vars_file.yaml-driven status population
	appPS, err := appClient.GetApplicationPS(ctx, app.ID)
	if err != nil {
		return fmt.Errorf("failed to get application pods for next steps: %w", err)
	}

	// Every application is always deployed through a worker (WorkerID is NOT NULL).
	// Read the runtime type directly from the worker record — no CLI fallback needed.
	rt := runtimeTypes.RuntimeType(application.Worker.RuntimeType)

	// InstanceSlug is derived from the application UUID — same as at deploy time
	instanceSlug := catalogUtils.GenerateInstanceSlug(app.ID)

	logger.Infoln("\nNext Steps:")
	logger.Infoln("-------")

	for _, service := range application.Services {
		printServiceNextSteps(ctx, appClient, appPS, service, instanceSlug, rt)
	}

	// Print the info command regardless of whether any service has next.md
	logger.Infof("\n- For detailed endpoint information, use: `ai-services application info %s`\n", application.Name)

	return nil
}

// printServiceNextSteps renders and prints the next.md template for a single service.
func printServiceNextSteps(ctx context.Context, appClient *catalogClient.ApplicationClient, appPS *catalogTypes.ApplicationPSResponse, service catalogTypes.ApplicationService, instanceSlug string, rt runtimeTypes.RuntimeType) {
	params := map[string]string{}
	params["SERVICE_NAME"] = service.Type

	// Populate endpoint URLs from the service endpoints stored in the DB
	for _, endpoint := range service.Endpoints {
		urlType, urlTypeOk := endpoint["type"].(string)
		url, urlOk := endpoint["url"].(string)
		if urlTypeOk && urlOk {
			params[strings.ToUpper(urlType)+"_URL"] = url
		}
	}

	rawFiles, err := appClient.GetServiceSteps(ctx, service.CatalogID, string(rt))
	if err != nil {
		logger.Warningf("Failed to load next steps for service '%s': %v\n", service.CatalogID, err)

		return
	}

	// Populate status params generically from vars_file.yaml
	if err := populateStatusFromVarsFile(rawFiles, params, appPS.Services, instanceSlug, rt); err != nil {
		logger.WarningfCtx(ctx, "failed to populate status for '%s': %v\n", service.CatalogID, err)
	}

	tmpls, err := parseStepsTemplates(rawFiles)
	if err != nil {
		logger.Warningf("Failed to parse next steps templates for service '%s': %v\n", service.CatalogID, err)

		return
	}

	if err = printNextStepsMD(tmpls, params); err != nil {
		logger.Warningf("Failed to render next steps for service '%s': %v\n", service.CatalogID, err)
	}
}

// printNextStepsMD renders and prints the next.md template for a service.
func printNextStepsMD(tmpls map[string]*template.Template, params map[string]string) error {
	tmpl, ok := tmpls["next.md"]
	if !ok {
		// next.md doesn't exist for this service, skip
		return nil
	}

	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, params); err != nil {
		return fmt.Errorf("failed to execute next.md: %w", err)
	}

	value := rendered.String()

	// Print the template content if available
	if strings.TrimSpace(value) != "" {
		logger.Infoln(value)
	}

	return nil
}

// resolveDeployRuntimeType returns the RuntimeType for the target worker by
// querying the catalog. The worker must be registered and connected; an error
// is returned otherwise so that the create call fails fast before any API work.
func resolveDeployRuntimeType(ctx context.Context) (runtimeTypes.RuntimeType, error) {
	wc, err := catalogClient.NewWorkerClient(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to create worker client: %w", err)
	}

	workers, err := wc.ListWorkers(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to list workers: %w", err)
	}

	for _, w := range workers {
		if strings.EqualFold(w.Name, workerName) {
			if w.RuntimeType == "" {
				return "", fmt.Errorf("worker %q has no runtime type", workerName)
			}

			return runtimeTypes.RuntimeType(w.RuntimeType), nil
		}
	}

	return "", fmt.Errorf("worker %q is not registered or not connected; run 'worker join' first", workerName)
}
