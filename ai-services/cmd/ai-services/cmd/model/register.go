package model

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/spinner"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

var (
	modelPollInterval = 5 * time.Second
	modelPollTimeout  = 20 * time.Minute
)

type registerOptions struct {
	name           string
	componentType  string
	provider       string
	model          string
	profile        string
	deploymentType string
	worker         string
	apiKey         string
	promptAPIKey   bool
	rawParams      []string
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

			if opts.promptAPIKey {
				key, err := readAPIKey()
				if err != nil {
					return err
				}
				opts.apiKey = key
			}

			return runRegister(cmd.Context(), opts)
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

  # Register a remote WatsonX LLM connector (API key is prompted securely)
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

  # Register a remote hosted vLLM connector
  ai-services model register ext-vllm \
    --deployment-type remote \
    --type llm \
    --provider hosted_vllm \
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
	cmd.Flags().BoolVar(&opts.promptAPIKey, "api-key", false,
		"Provide an API key for model authentication (optional); prompted securely, or read from stdin when piped")
	cmd.Flags().StringSliceVar(&opts.rawParams, "params", []string{}, "Inline key=value pairs for provider-specific config")

	_ = cmd.MarkFlagRequired("type")
	_ = cmd.MarkFlagRequired("provider")
	_ = cmd.MarkFlagRequired("model")
}

// readAPIKey reads the API key from a secure terminal prompt, or from the first
// line of stdin when it is piped. Returns an error if the key is empty.
func readAPIKey() (string, error) {
	var key string

	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "API key: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr) // newline after hidden input
		if err != nil {
			return "", fmt.Errorf("read API key: %w", err)
		}
		key = strings.TrimSpace(string(b))
	} else {
		scanner := bufio.NewScanner(os.Stdin)
		if scanner.Scan() {
			key = strings.TrimSpace(scanner.Text())
		}
		if err := scanner.Err(); err != nil {
			return "", fmt.Errorf("read API key from stdin: %w", err)
		}
	}

	if key == "" {
		return "", errors.New("API key must not be empty")
	}

	return key, nil
}

func runRegister(ctx context.Context, opts registerOptions) error {
	req, err := buildCreateModelRequest(opts)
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

func resolveDeploymentType(opts registerOptions) (string, error) {
	depType := strings.ToLower(strings.TrimSpace(opts.deploymentType))
	if depType == "" {
		if opts.provider == "watsonx" || opts.provider == "hosted_vllm" {
			return catalogClient.ModelDeploymentRemote, nil
		}

		return catalogClient.ModelDeploymentLocal, nil
	}

	if depType != catalogClient.ModelDeploymentLocal && depType != catalogClient.ModelDeploymentRemote {
		return "", fmt.Errorf("invalid deployment-type '%s': must be 'local' or 'remote'", opts.deploymentType)
	}

	return depType, nil
}

func validateDeploymentFlags(depType string, opts registerOptions) error {
	if depType == catalogClient.ModelDeploymentLocal {
		return nil
	}

	if opts.profile != "" {
		return errors.New("flag \"--profile\" is not applicable for remote models")
	}
	if opts.worker != "" {
		return errors.New("flag \"--worker\" is not applicable for remote models")
	}

	return nil
}

func buildModelParams(depType string, opts registerOptions) (map[string]any, error) {
	parsedParams, err := utils.ParseKeyValues(opts.rawParams)
	if err != nil {
		return nil, fmt.Errorf("invalid params format: %w", err)
	}

	params := make(map[string]any, len(parsedParams))
	for k, v := range parsedParams {
		params[k] = v
	}

	if opts.apiKey != "" {
		if depType == catalogClient.ModelDeploymentRemote {
			params["api_key"] = opts.apiKey
		} else {
			params["apiKey"] = opts.apiKey
		}
	}

	return params, nil
}

func buildCreateModelRequest(opts registerOptions) (*catalogClient.CreateModelRequest, error) {
	depType, err := resolveDeploymentType(opts)
	if err != nil {
		return nil, err
	}

	if err := validateDeploymentFlags(depType, opts); err != nil {
		return nil, err
	}

	params, err := buildModelParams(depType, opts)
	if err != nil {
		return nil, err
	}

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

	var lastErr error
	aborted := false

	err := cliUtils.PollUntil(ctx, opts, func(ctx context.Context) (bool, error) {
		m, err := modelClient.GetModel(ctx, id)
		if err != nil {
			// Client errors (e.g. 401, 403, 404) will not resolve by retrying, so fail fast.
			if cliUtils.IsPermanentPollError(err) {
				aborted = true

				return false, fmt.Errorf("failed to get status of model '%s': %w", name, err)
			}

			// Tolerate transient errors and keep polling, remembering the last one.
			lastErr = err

			return false, nil
		}

		s.UpdateMessage(fmt.Sprintf("%s (status: %s)", waitMsg, m.Status))

		return evaluateModelStatus(name, m)
	})
	if err != nil {
		// On timeout, surface the last transient error so the real cause is not hidden.
		if !aborted && lastErr != nil && ctx.Err() == nil {
			err = fmt.Errorf("%w (last error: %v)", err, lastErr)
		}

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
