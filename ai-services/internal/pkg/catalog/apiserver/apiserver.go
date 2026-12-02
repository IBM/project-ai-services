// Package apiserver provides the implementation of the API server for the AI Launchpad Catalog.
// It includes the setup of routes, authentication, and server configuration.
//
//	@title						AI Launchpad Catalog API
//	@version					1.0
//	@description				API server for managing AI Launchpad catalog, applications, and authentication
//	@termsOfService				http://swagger.io/terms/
//
//	@contact.name				API Support
//	@contact.url				https://github.com/project-ai-services/ai-services
//	@contact.email				support@example.com
//
//	@license.name				Apache 2.0
//	@license.url				http://www.apache.org/licenses/LICENSE-2.0.html
//
//	@host						localhost:8080
//	@BasePath					/api/v1
//
//	@tag.name					Authentication
//	@tag.description			Authentication and authorization endpoints
//
//	@tag.name					Applications
//	@tag.description			Application management endpoints
//
//	@tag.name					Catalog
//	@tag.description			Catalog endpoints for architectures and services
//
//	@securityDefinitions.apikey	BearerAuth
//	@in							header
//	@name						Authorization
//	@description				Type "Bearer" followed by a space and JWT token.
package apiserver

import (
	"context"
	"fmt"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/handlers"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/auth"
	bundlesvc "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle"
	openshiftroutes "github.com/project-ai-services/ai-services/internal/pkg/catalog/cli/common/openshift/routes"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	workerConstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/gateway"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/registry"
)

// APIServerOptions defines the configuration options for the API server such as the port to listen
// on and the authentication provider.
type APIServerOptions struct {
	Port               int
	AuthService        auth.Service
	TokenManager       *auth.TokenManager
	Blacklist          repository.TokenBlacklist
	ApplicationService repository.ApplicationServiceInterface
	DatasourceService  repository.DatasourceServiceInterface
	ModelService       repository.ModelServiceInterface
	BundleService      bundlesvc.BundleServiceInterface
	CatalogProvider    *catalog.CatalogProvider
	// ServiceTokenHandler serves the JWKS and the service-token, authorize and exchange endpoints.
	ServiceTokenHandler *handlers.ServiceTokenHandler

	// WorkerGatewayPort is the port the gRPC worker gateway listens on.
	// Defaults to 9191 when zero.
	WorkerGatewayPort int
	// WorkerRegistry holds the in-memory state of all connected workers and owns
	// the bootstrap token store.
	WorkerRegistry *registry.Registry
	// WorkerRepository is the DB-backed store for worker rows.
	WorkerRepository dbrepo.WorkerRepository
}

// APIserver represents the API server instance, holding the configuration and authentication provider.
type APIserver struct {
	port               int
	authService        auth.Service
	tokenManager       *auth.TokenManager
	blacklist          repository.TokenBlacklist
	applicationService repository.ApplicationServiceInterface
	datasourceService  repository.DatasourceServiceInterface
	modelService       repository.ModelServiceInterface
	bundleService      bundlesvc.BundleServiceInterface
	catalogProvider    *catalog.CatalogProvider
	serviceTokenH      *handlers.ServiceTokenHandler

	workerGatewayPort int
	workerRegistry    *registry.Registry
	workerRepository  dbrepo.WorkerRepository
}

// NewAPIserver creates a new instance of the API server with the provided options, setting default values where necessary.
func NewAPIserver(options APIServerOptions) *APIserver {
	// Set default port if not provided
	if options.Port == 0 {
		options.Port = 8080
	}
	if options.WorkerGatewayPort == 0 {
		options.WorkerGatewayPort = workerConstants.WorkerGatewayPort
	}

	return &APIserver{
		port:               options.Port,
		authService:        options.AuthService,
		tokenManager:       options.TokenManager,
		blacklist:          options.Blacklist,
		applicationService: options.ApplicationService,
		datasourceService:  options.DatasourceService,
		modelService:       options.ModelService,
		bundleService:      options.BundleService,
		catalogProvider:    options.CatalogProvider,
		serviceTokenH:      options.ServiceTokenHandler,
		workerGatewayPort:  options.WorkerGatewayPort,
		workerRegistry:     options.WorkerRegistry,
		workerRepository:   options.WorkerRepository,
	}
}

// Start initializes the API server and begins listening for incoming requests on the configured port.
// It sets up the router with authentication middleware and routes, and starts the gRPC worker gateway.
// ctx should be a signal-aware context (e.g. from signal.NotifyContext) so that SIGINT/SIGTERM
// trigger graceful shutdown of the gateway and sweeper.
func (a *APIserver) Start(ctx context.Context) error {
	// Wrap with CancelCause so the gateway can abort the whole process if Serve fails.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	// Start the gRPC worker gateway.
	if vars.RuntimeFactory == nil {
		return fmt.Errorf("runtime factory not initialised: --runtime flag is required")
	}

	gw, err := gateway.New(ctx, a.workerRegistry, vars.RuntimeFactory.GetRuntimeType())
	if err != nil {
		return fmt.Errorf("failed to initialise worker gateway: %w", err)
	}
	gatewayAddr := fmt.Sprintf(":%d", a.workerGatewayPort)
	if err := gw.Start(ctx, cancel, gatewayAddr); err != nil {
		return fmt.Errorf("failed to start worker gateway: %w", err)
	}
	logger.InfofCtx(ctx, "Worker gateway started on %s", gatewayAddr)

	// On OpenShift the Caddy Admin API is reachable from this pod only, so the LiteLLM and
	// catalog-auth ingress routes are registered here rather than by the CLI (as they are on Podman).
	if vars.RuntimeFactory.GetRuntimeType() == types.RuntimeTypeOpenShift {
		go func() {
			if err := openshiftroutes.RegisterIngress(ctx); err != nil && ctx.Err() == nil {
				logger.ErrorfCtx(ctx, "failed to register the control-plane ingress routes: %v", err)
			}
		}()
	}

	r := CreateRouter(a.authService, a.tokenManager, a.blacklist, a.applicationService, a.workerRegistry, a.workerRepository, a.workerGatewayPort, a.datasourceService, a.bundleService, a.catalogProvider, a.modelService, a.serviceTokenH)

	if err := r.Run(fmt.Sprintf(":%d", a.port)); err != nil {
		return err
	}

	// If ctx was cancelled by a gateway failure, surface that cause.
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}

	return nil
}
