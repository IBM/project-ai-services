package model

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogUtils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/spinner"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

var (
	modelPollInterval = 5 * time.Second
	modelPollTimeout  = 20 * time.Minute

	// promptAPIKey reads the API key from the user; a variable so tests can stub it.
	promptAPIKey = catalogUtils.PromptAPIKeyValue
)

type registerOptions struct {
	name           string
	componentType  string
	provider       string
	model          string
	profile        string
	deploymentType string
	worker         string
	rawParams      []string
	apiKey         bool
}

func newRegisterCmd() *cobra.Command {
	var opts registerOptions

	cmd := &cobra.Command{
		Use:   "register [name]",
		Short: "Register a model",
		Long: `Registers a model, local or remote.

A local model starts a pod on a worker and registers its route with LiteLLM (asynchronous).
A remote model registers an external endpoint as a connector and validates connectivity (synchronous).

Arguments:
  [name] : Model name (required)`,
		Example: registerExamples(),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			opts.name = args[0]

			depType, err := resolveDeploymentType(opts)
			if err != nil {
				return err
			}

			if err := validateDeploymentFlags(depType, opts); err != nil {
				return err
			}

			return runRegister(cmd.Context(), opts, depType)
		},
	}

	initRegisterFlags(cmd, &opts)

	return cmd
}

func registerExamples() string {
	return `  # Register a local vLLM-Spyre LLM model
  ai-services model register granite-llm \
    --type llm \
    --provider vllm-spyre \
    --model ibm-granite/granite-3.3-8b-instruct \
    --profile compact-4k

  # Register a local vLLM-CPU embedding model
  ai-services model register granite-embed \
    --type embedding \
    --provider vllm-cpu \
    --model ibm-granite/granite-embedding-125m-english \
    --profile standard

  # Register a remote WatsonX LLM connector (--api-key prompts for the key securely)
  ai-services model register prod-watsonx \
    --deployment-type remote \
    --type llm \
    --provider watsonx \
    --api-key \
    --params api_base=https://us-south.ml.cloud.ibm.com,project_id=my-project-id \
    --model ibm/granite-4-h-small

  # Register a remote model with the API key piped via stdin (not recorded in shell history)
  echo "$MY_API_KEY" | ai-services model register prod-watsonx \
    --deployment-type remote \
    --type llm \
    --provider watsonx \
    --api-key \
    --params api_base=https://us-south.ml.cloud.ibm.com,project_id=my-project-id \
    --model ibm/granite-4-h-small

  # Register a remote hosted vLLM connector (omit --api-key if the endpoint has no authentication)
  ai-services model register ext-vllm \
    --deployment-type remote \
    --type llm \
    --provider hosted_vllm \
    --api-key \
    --params api_base=http://vllm.example.com:8000/v1 \
    --model ibm-granite/granite-3.3-8b-instruct`
}

func initRegisterFlags(cmd *cobra.Command, opts *registerOptions) {
	cmd.Flags().StringVarP(&opts.componentType, "type", "t", "", "Component type: llm, embedding, reranker (required)")
	cmd.Flags().StringVarP(&opts.provider, "provider", "p", "", "Backend provider: vllm-cpu, vllm-spyre, watsonx, hosted_vllm (required)")
	cmd.Flags().StringVar(&opts.model, "model", "", "Model identifier from catalog (e.g. ibm-granite/granite-3.3-8b-instruct) (required)")
	cmd.Flags().StringVar(&opts.profile, "profile", "", "Hardware profile ID (e.g. compact-4k) — optional, local models only")
	cmd.Flags().StringVar(&opts.deploymentType, "deployment-type", "", "Deployment type: local, remote (default: local or inferred from provider)")
	cmd.Flags().StringVar(&opts.worker, "worker", "", "Target worker name to deploy to (optional, local models only)")
	cmd.Flags().StringSliceVar(&opts.rawParams, "params", []string{}, "Inline key=value pairs for provider-specific config")
	cmd.Flags().BoolVar(&opts.apiKey, "api-key", false, "Prompt for the provider API key (remote models only)")

	_ = cmd.MarkFlagRequired("type")
	_ = cmd.MarkFlagRequired("provider")
	_ = cmd.MarkFlagRequired("model")
}

func runRegister(ctx context.Context, opts registerOptions, depType string) error {
	req, err := buildCreateModelRequest(opts, depType)
	if err != nil {
		return err
	}

	modelClient, err := catalogClient.NewModelClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create model client: %w", err)
	}

	logger.Infof("Registering model '%s'...\n", opts.name)
	resp, err := modelClient.CreateModel(ctx, req)
	if err != nil {
		return registerError(opts.name, err)
	}

	if req.DeploymentType == catalogClient.ModelDeploymentRemote {
		logger.Infof("Model '%s' registered successfully (ID: %s)\n", opts.name, resp.ID)

		return nil
	}

	logger.Infof("Model registration initiated (ID: %s)\n", resp.ID)

	return waitForModelReady(ctx, modelClient, resp.ID, opts.name)
}

// isLocalProvider reports whether the provider can deploy a model locally.
func isLocalProvider(provider string) bool {
	return provider == catalogConstants.ComponentProviderVLLMCPU || provider == catalogConstants.ComponentProviderVLLMSpyre
}

// isRemoteProvider reports whether the provider can register a remote model.
func isRemoteProvider(provider string) bool {
	return provider == catalogConstants.ConnectorProviderWatsonx || provider == catalogConstants.ConnectorProviderHostedVLLM
}

func resolveDeploymentType(opts registerOptions) (string, error) {
	depType := strings.ToLower(strings.TrimSpace(opts.deploymentType))
	if depType == "" {
		if isRemoteProvider(opts.provider) {
			return catalogClient.ModelDeploymentRemote, nil
		}

		return catalogClient.ModelDeploymentLocal, nil
	}

	if depType != catalogClient.ModelDeploymentLocal && depType != catalogClient.ModelDeploymentRemote {
		return "", fmt.Errorf("invalid deployment-type '%s': must be 'local' or 'remote'", opts.deploymentType)
	}

	return depType, nil
}

// validateDeploymentFlags checks that the provider and the flags are valid for the resolved deployment type.
// A local model needs a local provider and cannot take --api-key.
// A remote model needs a remote provider and cannot take --profile or --worker.
func validateDeploymentFlags(depType string, opts registerOptions) error {
	switch depType {
	case catalogClient.ModelDeploymentLocal:
		switch {
		case !isLocalProvider(opts.provider):
			return fmt.Errorf("provider '%s' is not supported for local deployment: must be one of %s, %s",
				opts.provider, catalogConstants.ComponentProviderVLLMCPU, catalogConstants.ComponentProviderVLLMSpyre)
		case opts.apiKey:
			return errors.New("flag \"--api-key\" is not applicable for local models")
		}
	case catalogClient.ModelDeploymentRemote:
		// The provider must be a remote one, and local-only flags are not allowed.
		switch {
		case !isRemoteProvider(opts.provider):
			return fmt.Errorf("provider '%s' is not supported for remote deployment: must be one of %s, %s",
				opts.provider, catalogConstants.ConnectorProviderWatsonx, catalogConstants.ConnectorProviderHostedVLLM)
		case opts.profile != "":
			return errors.New("flag \"--profile\" is not applicable for remote models")
		case opts.worker != "":
			return errors.New("flag \"--worker\" is not applicable for remote models")
		}
	}

	return nil
}

func buildModelParams(parsedParams map[string]string, apiKey string) map[string]any {
	params := make(map[string]any, len(parsedParams))
	for k, v := range parsedParams {
		params[k] = v
	}

	if apiKey != "" {
		params[catalogConstants.ParamAPIKey] = apiKey
	}

	return params
}

// buildCreateModelRequest builds the request for an already validated deployment type.
// It prompts for the API key last, only when --api-key is set, so the user is not asked for a key on invalid input.
func buildCreateModelRequest(opts registerOptions, depType string) (*catalogClient.CreateModelRequest, error) {
	parsedParams, err := utils.ParseKeyValues(opts.rawParams)
	if err != nil {
		return nil, fmt.Errorf("invalid params format: %w", err)
	}

	var apiKey string
	if opts.apiKey {
		apiKey, err = promptAPIKey()
		if err != nil {
			return nil, err
		}
	}

	params := buildModelParams(parsedParams, apiKey)

	return &catalogClient.CreateModelRequest{
		DeploymentType: depType,
		ComponentType:  opts.componentType,
		Name:           opts.name,
		ProviderID:     opts.provider,
		Model:          opts.model,
		Profile:        opts.profile,
		WorkerName:     opts.worker,
		Params:         params,
	}, nil
}

func waitForModelReady(ctx context.Context, modelClient *catalogClient.ModelClient, id, name string) error {
	waitMsg := fmt.Sprintf("Waiting for model '%s' to be ready...", name)
	s := spinner.New(waitMsg)
	s.Start(ctx)

	opts := cliUtils.PollOptions{
		Interval: modelPollInterval,
		Timeout:  modelPollTimeout,
		Name:     fmt.Sprintf("model '%s'", name),
	}

	err := cliUtils.PollUntil(ctx, opts, func(ctx context.Context) (bool, error) {
		m, err := modelClient.GetModelWithRefresh(ctx, id)
		if err != nil {
			// TODO: handle transient errors (e.g. network blips, 5xx responses) by retrying
			// instead of aborting the poll on the first failure.
			return false, fmt.Errorf("failed to get status of model '%s': %w", name, err)
		}

		s.UpdateMessage(fmt.Sprintf("%s (status: %s)", waitMsg, m.Status))

		return evaluateModelStatus(name, m)
	})
	if err != nil {
		s.Fail(fmt.Sprintf("Model '%s' registration failed: %v", name, err))

		return err
	}

	s.Stop(fmt.Sprintf("Model '%s' is ready!", name))

	return nil
}

// evaluateModelStatus maps a model status to the poll result: done, keep polling, or abort.
func evaluateModelStatus(name string, m *catalogClient.ModelDetail) (bool, error) {
	switch m.Status {
	case catalogClient.ModelStatusRunning:
		return true, nil
	case catalogClient.ModelStatusError:
		errMsg := m.Message
		if errMsg == "" {
			errMsg = "deployment failed"
		}

		return false, fmt.Errorf("model '%s' deployment failed: %s", name, errMsg)
	case catalogClient.ModelStatusDeleting:
		return false, fmt.Errorf("model '%s' is being deleted", name)
	}

	return false, nil
}

func registerError(name string, err error) error {
	var httpErr *catalogClient.HTTPError
	if !errors.As(err, &httpErr) {
		return fmt.Errorf("failed to register model: %w", err)
	}

	switch httpErr.StatusCode {
	case http.StatusBadRequest:
		return fmt.Errorf("invalid request: %s", httpErr.Message)
	case http.StatusConflict:
		return fmt.Errorf("model '%s' conflict: %s", name, httpErr.Message)
	case http.StatusUnprocessableEntity:
		return fmt.Errorf("connectivity check failed for model '%s': %s", name, httpErr.Message)
	default:
		return fmt.Errorf("failed to register model '%s': %w", name, err)
	}
}
