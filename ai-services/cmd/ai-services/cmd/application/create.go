package application

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"strings"
	"text/template"
	"time"

	"github.com/spf13/cobra"

	apiModels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	catalogUtils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	appFlags "github.com/project-ai-services/ai-services/internal/pkg/cli/constants/application"
	cliutils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

const (
	// Polling configuration.
	pollInterval       = 20 * time.Second
	pollTimeout        = 20 * time.Minute
	paramSplitParts    = 2
	expectedParamParts = 2
)

// Variables for flags placeholder.
var (
	// common flags.
	templateName string
	rawArgParams []string
	argParams    map[string]string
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
	return `  # Deploy using the local worker
  ai-services application create rag --template rag

  # Deploy to a specific remote worker
  ai-services application create rag --template rag --worker node-1

  # Deploy with extra parameters
  ai-services application create rag --template rag --params reranker.vllm-cpu=true

  # Deploy in CPU mode
  ai-services application create rag --template rag --params reranker.vllm-cpu=true,llm.vllm-cpu=true`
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
	payload, err := buildCatalogPayload(ctx, appClient, appName)
	if err != nil {
		return err
	}

	// 4. Create application via catalog API
	logger.Infof("Creating application '%s' using template '%s'...\n", appName, templateName)
	var resp *apiModels.CreateApplicationResponse
	err = utils.Retry(ctx, vars.RetryCount, vars.RetryInterval, nil, func() error {
		var createErr error
		resp, createErr = appClient.CreateApplication(ctx, payload)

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
func buildCatalogPayload(ctx context.Context, appClient *catalogClient.ApplicationClient, appName string) (*apiModels.CreateApplicationRequest, error) {
	source, err := catalogClient.NewCatalogSource(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to initialise catalog source: %w", err)
	}

	// Resolve the target runtime once here so all downstream calls use the same value.
	deployRT, err := resolveDeployRuntimeType(ctx)
	if err != nil {
		return nil, err
	}

	// Try architecture first; fall through to service on not-found.
	arch, err := source.LoadArchitecture(ctx, templateName)
	if err == nil {
		return buildArchitecturePayload(ctx, appClient, source, arch, appName, deployRT)
	}

	svc, err := source.LoadService(ctx, templateName)
	if err == nil {
		return buildServicePayload(ctx, appClient, svc.ID, appName, deployRT)
	}

	return nil, fmt.Errorf("template '%s' not found as architecture or service", templateName)
}

// pollApplicationStatus polls the application status until it's ready or fails.
func pollApplicationStatus(ctx context.Context, appClient *catalogClient.ApplicationClient, appName, id string) error {
	logger.Infof("Waiting for application '%s' to be ready...\n", appName)

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	timeout := time.After(pollTimeout)

	for {
		select {
		case <-timeout:
			return fmt.Errorf("timeout waiting for application '%s' to be ready", appName)

		case <-ticker.C:
			app, err := appClient.GetApplicationWithRefresh(ctx, id)
			if err != nil {
				return fmt.Errorf("failed to get application status: %w", err)
			}

			done, err := handleApplicationStatus(ctx, app, appName)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		}
	}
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

// buildArchitecturePayload builds the payload for an architecture deployment.
func buildArchitecturePayload(ctx context.Context, appClient *catalogClient.ApplicationClient, _ catalogClient.CatalogSource, arch *catalogTypes.Architecture, appName string, deployRT runtimeTypes.RuntimeType) (*apiModels.CreateApplicationRequest, error) {
	// Get deploy options for the architecture, scoped to the target runtime.
	deployOptions, err := appClient.GetArchitectureDeployOptions(ctx, arch.ID, string(deployRT))
	if err != nil {
		return nil, fmt.Errorf("failed to get deploy options: %w", err)
	}

	// Build services list using deploy options
	services := make([]apiModels.Service, 0, len(arch.Services))
	for _, svcRef := range arch.Services {
		// Find the corresponding deploy options service
		var svcDeployOpts *catalogTypes.DeployOptionsService
		for i := range deployOptions.Services {
			if deployOptions.Services[i].ID == svcRef.ID {
				svcDeployOpts = &deployOptions.Services[i]

				break
			}
		}

		if svcDeployOpts == nil {
			return nil, fmt.Errorf("deploy options not found for service '%s'", svcRef.ID)
		}

		svc, err := buildServiceEntryWithDeployOptions(ctx, appClient, svcRef.ID, svcDeployOpts, deployRT)
		if err != nil {
			return nil, fmt.Errorf("failed to build service '%s': %w", svcRef.ID, err)
		}
		services = append(services, svc)
	}

	return &apiModels.CreateApplicationRequest{
		CatalogID:  arch.ID,
		Name:       appName,
		Services:   services,
		Version:    arch.Version,
		WorkerName: workerName,
	}, nil
}

// buildServicePayload builds the payload for a standalone service deployment.
func buildServicePayload(ctx context.Context, appClient *catalogClient.ApplicationClient, serviceID, appName string, deployRT runtimeTypes.RuntimeType) (*apiModels.CreateApplicationRequest, error) {
	// Get deploy options for the service, scoped to the target runtime.
	deployOptions, err := appClient.GetServiceDeployOptions(ctx, serviceID, string(deployRT))
	if err != nil {
		return nil, fmt.Errorf("failed to get deploy options: %w", err)
	}

	svc, err := buildServiceEntryWithDeployOptions(ctx, appClient, serviceID, deployOptions, deployRT)
	if err != nil {
		return nil, fmt.Errorf("failed to build service: %w", err)
	}

	return &apiModels.CreateApplicationRequest{
		CatalogID:  serviceID,
		Name:       appName,
		Services:   []apiModels.Service{svc},
		Version:    svc.Version,
		WorkerName: workerName,
	}, nil
}

// buildServiceEntryWithDeployOptions builds a single service entry with its components using deploy options.
func buildServiceEntryWithDeployOptions(ctx context.Context, appClient *catalogClient.ApplicationClient, serviceID string, deployOptions *catalogTypes.DeployOptionsService, deployRT runtimeTypes.RuntimeType) (apiModels.Service, error) {
	// Build components list from deploy options
	components := make([]apiModels.Component, 0, len(deployOptions.Components))
	for _, compDeployOpt := range deployOptions.Components {
		// Get component configuration from argParams (provider-specific params)
		providerParams := extractComponentParamsForService(serviceID, compDeployOpt.Type, argParams)

		// Determine provider ID and get its params
		providerID, userParams, err := selectProviderFromDeployOptions(compDeployOpt, providerParams)
		if err != nil {
			return apiModels.Service{}, err
		}

		if providerID == "" {
			return apiModels.Service{}, fmt.Errorf("no provider found for component type '%s'", compDeployOpt.Type)
		}

		// Find the selected provider to get its version
		var providerVersion string
		var providerFound bool
		for _, p := range compDeployOpt.Providers {
			if p.ID == providerID {
				providerVersion = p.Version
				providerFound = true

				break
			}
		}

		// If provider not found in deploy options, return error
		if !providerFound {
			return apiModels.Service{}, fmt.Errorf("provider '%s' not found in deploy options for component type '%s'", providerID, compDeployOpt.Type)
		}

		// Fetch schema and apply defaults, merging with user params
		componentParamsAny, err := applySchemaDefaults(ctx, appClient, compDeployOpt.Type, providerID, deployRT, userParams)
		if err != nil {
			logger.Warningf("Failed to apply schema defaults for %s/%s: %v\n", compDeployOpt.Type, providerID, err)
			// Continue with user-provided params only
			componentParamsAny = make(map[string]any)
			for k, v := range userParams {
				componentParamsAny[k] = v
			}
		}

		components = append(components, apiModels.Component{
			ComponentType: compDeployOpt.Type,
			ProviderID:    providerID,
			Params:        componentParamsAny,
			Version:       providerVersion,
		})
	}

	// Extract service-level parameters (excluding component params)
	serviceParams := extractServiceParams(serviceID, deployOptions.Components, argParams)

	return apiModels.Service{
		CatalogID:  serviceID,
		Components: components,
		Params:     serviceParams,
		Version:    deployOptions.Version,
	}, nil
}

// extractServiceParams extracts service-level parameters from argParams, excluding component params.
// Format: {serviceID}.{param} -> {param}.
// Excludes: {serviceID}.{componentType}.{param} (those are component params).
// Nested dot-notation keys (e.g. backend.systemPrompt) are expanded into nested maps.
func extractServiceParams(serviceID string, components []catalogTypes.DeployOptionsComponent, allParams map[string]string) map[string]any {
	serviceParams := make(map[string]any)
	servicePrefix := serviceID + "."

	// Build a set of component types for this service.
	componentTypes := make(map[string]bool)
	for _, comp := range components {
		componentTypes[comp.Type] = true
	}

	for key, value := range allParams {
		after, ok := strings.CutPrefix(key, servicePrefix)
		if !ok {
			continue
		}

		// Check if this is a component parameter by seeing if it starts with a known component type.
		isComponentParam := isComponentParameter(after, componentTypes)

		// Only add to service params if it's not a component param.
		if !isComponentParam {
			setNestedParam(serviceParams, after, value)
		}
	}

	return serviceParams
}

// setNestedParam sets a value in a nested map using a dot-notation key.
// e.g. setNestedParam(m, "backend.systemPrompt", "hello") → m["backend"]["systemPrompt"] = "hello".
func setNestedParam(m map[string]any, dotKey string, value string) {
	parts := strings.SplitN(dotKey, ".", paramSplitParts)
	if len(parts) == 1 {
		m[dotKey] = value

		return
	}

	nested, ok := m[parts[0]].(map[string]any)
	if !ok {
		nested = make(map[string]any)
		m[parts[0]] = nested
	}

	setNestedParam(nested, parts[1], value)
}

// isComponentParameter checks if a parameter belongs to a component.
func isComponentParameter(param string, componentTypes map[string]bool) bool {
	for compType := range componentTypes {
		if strings.HasPrefix(param, compType+".") {
			return true
		}
	}

	return false
}

// extractComponentParamsForService extracts parameters for a specific component type from argParams.
// Supports provider-specific params:
// - Provider only: {componentType}.{providerID} (e.g., llm.vllm-cpu) - selects provider with defaults.
// - Provider with params: {componentType}.{providerID}.{param} (e.g., llm.vllm-cpu.model).
// - Service-specific: {serviceID}.{componentType}.{providerID}[.{param}] (e.g., chat.llm.vllm-cpu or chat.llm.vllm-cpu.model).
// Returns a map with provider as key and params as value.
// Warns if a provider is explicitly set to false with no other provider selected.
func extractComponentParamsForService(serviceID string, componentType string, allParams map[string]string) map[string]map[string]string {
	providerParams := make(map[string]map[string]string)
	falseProviders := make(map[string]bool)

	// Extract global component params: {componentType}.{providerID}[.{param}].
	extractProviderParams(componentType+".", allParams, providerParams, falseProviders)

	// Extract service-specific component params (these override global).
	extractProviderParams(serviceID+"."+componentType+".", allParams, providerParams, falseProviders)

	// Warn if any provider was explicitly set to false but no other provider was selected.
	if len(falseProviders) > 0 && len(providerParams) == 0 {
		for providerID := range falseProviders {
			logger.Warningf("Provider '%s' for component type '%s' is set to 'false' but no other provider was specified; the default provider will be used\n", providerID, componentType)
		}
	}

	return providerParams
}

// extractProviderParams extracts provider parameters from allParams with the given prefix.
// For bare provider keys (e.g., llm.vllm-cpu=true/false):
//   - "true" selects the provider.
//   - "false" records the provider in falseProviders and skips it.
//   - Any other value logs a warning and is treated as "false".
func extractProviderParams(prefix string, allParams map[string]string, providerParams map[string]map[string]string, falseProviders map[string]bool) {
	for key, value := range allParams {
		after, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}

		// Split to get providerID and optional param.
		parts := strings.SplitN(after, ".", paramSplitParts)
		if len(parts) < 1 {
			continue
		}

		providerID := parts[0]

		// Bare provider key (e.g., llm.vllm-cpu=true/false).
		if len(parts) != expectedParamParts && !strings.EqualFold(value, "true") {
			// Any value other than "true" opts out of this provider.
			if !strings.EqualFold(value, "false") {
				logger.Warningf("Invalid value '%s' for provider parameter '%s': expected 'true' or 'false', treating as 'false'\n", value, key)
			}

			falseProviders[providerID] = true

			continue
		}

		// Ensure provider entry exists.
		if providerParams[providerID] == nil {
			providerParams[providerID] = make(map[string]string)
		}

		// Store nested param (e.g., llm.vllm-cpu.model=granite).
		if len(parts) == expectedParamParts {
			providerParams[providerID][parts[1]] = value
		}
	}
}

// selectProviderFromDeployOptions determines the provider ID for a component using deploy options.
// Priority:
// 1. User-specified provider (matched against deploy options).
// 2. Default-marked provider.
// 3. Provider is "vllm-spyre".
// 4. First available provider.
// Returns an error if multiple providers are explicitly selected for the same component type.
func selectProviderFromDeployOptions(compDeployOpt catalogTypes.DeployOptionsComponent, providerParams map[string]map[string]string) (string, map[string]string, error) {
	matchedProvider, defaultProvider, spyreProvider, firstProvider, err := collectProviderSelection(compDeployOpt, providerParams)
	if err != nil {
		return "", nil, err
	}

	if matchedProvider != "" {
		return matchedProvider, providerParams[matchedProvider], nil
	}

	if defaultProvider != "" {
		return defaultProvider, make(map[string]string), nil
	}

	if spyreProvider != "" {
		return spyreProvider, make(map[string]string), nil
	}

	return firstProvider, make(map[string]string), nil
}

func collectProviderSelection(compDeployOpt catalogTypes.DeployOptionsComponent, providerParams map[string]map[string]string) (string, string, string, string, error) {
	var matchedProvider string
	var defaultProvider string
	var spyreProvider string
	var firstProvider string

	for _, p := range compDeployOpt.Providers {
		if firstProvider == "" {
			firstProvider = p.ID
		}

		if spyreProvider == "" && p.ID == "vllm-spyre" {
			spyreProvider = p.ID
		}

		if p.Default {
			defaultProvider = p.ID
		}

		if _, selected := providerParams[p.ID]; !selected {
			continue
		}

		if matchedProvider != "" {
			return "", "", "", "", fmt.Errorf(
				"multiple providers specified for component type '%s': '%s' and '%s'. "+
					"Only one provider can be selected per component type",
				compDeployOpt.Type, matchedProvider, p.ID)
		}

		matchedProvider = p.ID
	}

	return matchedProvider, defaultProvider, spyreProvider, firstProvider, nil
}

// applySchemaDefaults fetches the component provider schema and applies default values.
// User-provided params override defaults.
func applySchemaDefaults(ctx context.Context, appClient *catalogClient.ApplicationClient, componentType, providerID string, rt runtimeTypes.RuntimeType, userParams map[string]string) (map[string]any, error) {
	// Fetch schema from API
	schema, err := appClient.GetComponentProviderParams(ctx, componentType, providerID, string(rt))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch schema: %w", err)
	}

	// Extract defaults from schema
	defaults := extractDefaultsFromSchema(schema)

	// Merge: start with defaults, override with user params
	result := make(map[string]any)
	maps.Copy(result, defaults)

	// Override with user-provided params (excluding 'provider' key)
	// Support nested parameters using dot notation (e.g., auth.password)
	for k, v := range userParams {
		if k != "provider" {
			setNestedParam(result, k, v)
		}
	}

	return result, nil
}

// extractDefaultsFromSchema extracts default values from a JSON schema.
func extractDefaultsFromSchema(schema map[string]any) map[string]any {
	defaults := make(map[string]any)

	// Check if schema has properties
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		return defaults
	}

	// Extract default value for each property
	for propName, propValue := range properties {
		if propMap, ok := propValue.(map[string]any); ok {
			if defaultValue, hasDefault := propMap["default"]; hasDefault {
				defaults[propName] = defaultValue
			}
		}
	}

	return defaults
}

// Made with Bob
