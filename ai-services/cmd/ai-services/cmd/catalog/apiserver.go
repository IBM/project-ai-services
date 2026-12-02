package catalog

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/project-ai-services/ai-services/cmd/ai-services/cmd/common"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/handlers"
	apirepository "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository"
	datasourceservice "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository/datasource_service"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/auth"
	bundlesvc "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle"
	connectorsync "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/connector_sync"
	modelsync "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/models/sync"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/sync"
	catalogclient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/miq"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	workerConstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	workerregistry "github.com/project-ai-services/ai-services/internal/pkg/worker/registry"
	"github.com/spf13/cobra"
)

const (
	defaultRandomSecretKeyLength = 32
	// bootstrapAdminID is the user ID of the seeded admin. It is the only identity
	// the Phase 1 resolver grants service roles to.
	bootstrapAdminID = "uid_1"
)

// loadDBConfig loads database configuration from environment variables.
func loadDBConfig() (db.Config, error) {
	portStr := utils.GetEnv("DB_PORT", strconv.Itoa(constants.DefaultDBPort))
	dbPort, err := strconv.Atoi(portStr)
	if err != nil {
		return db.Config{}, fmt.Errorf("invalid DB_PORT value '%s': %w", portStr, err)
	}

	dbConfig := db.Config{
		Host:     utils.GetEnv("DB_HOST", constants.DefaultDBHost),
		Port:     dbPort,
		User:     utils.GetEnv("DB_USER", constants.DefaultDBUser),
		Password: os.Getenv("DB_PASSWORD"),
		DBName:   utils.GetEnv("DB_NAME", constants.DefaultDBName),
		SSLMode:  utils.GetEnv("DB_SSLMODE", constants.DefaultSSLMode),
	}

	if dbConfig.Password == "" {
		return db.Config{}, fmt.Errorf("DB_PASSWORD environment variable is required")
	}

	return dbConfig, nil
}

// getOrGenerateSecretKey retrieves the JWT secret key from environment or generates a random one.
func getOrGenerateSecretKey() (string, error) {
	secretKey := os.Getenv("AUTH_JWT_SECRET")
	if len(secretKey) == 0 {
		logger.DebuglnCtx(context.Background(), "** WARNING: AUTH_JWT_SECRET environment variable not set. This is not recommended for production use. **")
		byteSecretKey, err := auth.GenerateRandomSecretKey(defaultRandomSecretKeyLength)
		if err != nil {
			return "", err
		}
		secretKey = string(byteSecretKey)
	}

	return secretKey, nil
}

// newConnectorSyncJob constructs a ConnectorSyncJob wired with all registered provider
// testers. The caller is responsible for calling Start. Extracted to keep
// buildAPIServerOptions within the line-length limit.
func newConnectorSyncJob(ctx context.Context, connectorRepo repository.ConnectorRepository, catalogProvider *catalog.CatalogProvider, encryptionKey string) *connectorsync.ConnectorSyncJob {
	return connectorsync.NewConnectorSyncJob(
		ctx,
		connectorRepo,
		catalogProvider,
		datasourceservice.DefaultTesters(),
		encryptionKey,
		connectorsync.DefaultConnectorSyncInterval,
	)
}

// startBackgroundServices starts the background sync services and returns a cleanup
// function that stops them. Extracted to keep buildAPIServerOptions within the line-length limit.
func startBackgroundServices(
	ctx context.Context,
	appRepo repository.ApplicationRepository,
	svcRepo repository.ServiceRepository,
	compRepo repository.ComponentRepository,
	svcDepRepo repository.ServiceDependencyRepository,
	connectorRepo repository.ConnectorRepository,
	catalogProvider *catalog.CatalogProvider,
	workerReg *workerregistry.Registry,
	encryptionKey string,
) (func(context.Context), error) {
	// Initialize sync service for background DB-Pod synchronization. Model sync runs inside the
	// same cycle, so applications and models are reconciled together at the same interval.
	// workerReg is passed so the sync service can use a RemoteRuntime for apps
	// deployed on remote workers.
	modelSyncer := modelsync.New(compRepo, connectorRepo, catalogProvider, catalogclient.NewLiteLLMClient())

	syncService, err := sync.NewSyncService(appRepo, svcRepo, compRepo, svcDepRepo, sync.DefaultSyncInterval, catalogProvider, workerReg, modelSyncer)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize sync service: %w", err)
	}
	syncService.Start(ctx)

	connectorSyncJob := newConnectorSyncJob(ctx, connectorRepo, catalogProvider, encryptionKey)
	connectorSyncJob.Start(ctx)

	return func(ctx context.Context) {
		syncService.Stop(ctx)
		connectorSyncJob.Stop(ctx)
	}, nil
}

// buildAPIServerOptions wires all service dependencies and returns the options
// needed to start the API server. pool.Close() and the returned cleanup func
// must be called by the caller.
func buildAPIServerOptions(ctx context.Context, pool *pgxpool.Pool, secretKey, adminUser, adminPassHash string, accessTTL, refreshTTL time.Duration, workerGatewayPort int, manageiqURL string, manageiqInsecure bool, serviceTokenTTL, serviceCredentialTTL time.Duration) (apiserver.APIServerOptions, func(), error) {
	encryptionKey := os.Getenv(constants.DBEncryptionKeyEnv)

	userRepo := apirepository.NewInMemoryUserRepoWithAdminHash(bootstrapAdminID, adminUser, "Admin", adminPassHash)
	tokenBlacklistRepo := repository.NewTokenBlacklistRepository(pool)
	blacklist := apirepository.NewDBTokenBlacklist(tokenBlacklistRepo)

	// Initialize repositories
	bundleRepo := repository.NewBundleRepository(pool)
	appRepo := repository.NewApplicationRepository(pool)
	svcRepo := repository.NewServiceRepository(pool)
	compRepo := repository.NewComponentRepository(pool)
	svcDepRepo := repository.NewServiceDependencyRepository(pool)
	connectorRepo := repository.NewConnectorRepository(pool)
	modelRepo := repository.NewModelRepository(pool)

	catalogProvider, err := catalog.NewCatalogProvider(bundleRepo)
	if err != nil {
		return apiserver.APIServerOptions{}, nil, fmt.Errorf("failed to initialize catalog provider: %w", err)
	}

	tokenMgr := auth.NewTokenManager(secretKey, accessTTL, refreshTTL)

	serviceTokenH, err := newServiceTokenHandler(ctx, pool, userRepo, encryptionKey, serviceTokenTTL, serviceCredentialTTL)
	if err != nil {
		return apiserver.APIServerOptions{}, nil, err
	}
	workerRepo := repository.NewWorkerRepository(pool)
	workerReg := workerregistry.New(workerRepo)

	datasourceSvc, err := apirepository.NewDatasourceService(connectorRepo, appRepo, svcDepRepo, catalogProvider, workerReg, serviceTokenH.InternalTokens())
	if err != nil {
		return apiserver.APIServerOptions{}, nil, fmt.Errorf("failed to initialize datasource service: %w", err)
	}

	modelSvc := apirepository.NewModelService(compRepo, connectorRepo, modelRepo, svcDepRepo, workerReg, catalogProvider)

	stopBackgroundServices, err := startBackgroundServices(ctx, appRepo, svcRepo, compRepo, svcDepRepo, connectorRepo, catalogProvider, workerReg, encryptionKey)
	if err != nil {
		return apiserver.APIServerOptions{}, nil, err
	}

	opts := apiserver.APIServerOptions{
		Port:                0, // set by caller
		AuthService:         newAuthService(userRepo, tokenMgr, blacklist, manageiqURL, manageiqInsecure),
		TokenManager:        tokenMgr,
		Blacklist:           blacklist,
		ApplicationService:  apirepository.NewApplicationService(appRepo, svcRepo, compRepo, svcDepRepo, catalogProvider, vars.RuntimeFactory.GetRuntimeType(), workerReg, connectorRepo, datasourceSvc, modelSvc, serviceTokenH.Credentials()),
		DatasourceService:   datasourceSvc,
		ModelService:        modelSvc,
		BundleService:       bundlesvc.NewBundleService(bundleRepo, svcRepo, compRepo, catalogProvider),
		CatalogProvider:     catalogProvider,
		ServiceTokenHandler: serviceTokenH,
		WorkerGatewayPort:   workerGatewayPort,
		WorkerRegistry:      workerReg,
		WorkerRepository:    workerRepo,
	}
	cleanup := func() {
		blacklist.Stop()
		stopBackgroundServices(ctx)
	}

	return opts, cleanup, nil
}

// newServiceTokenHandler wires the ES256 signer, the Phase 1 bootstrap-admin resolver, the
// authorization-code store and the service-credential store. It fails when DB_ENCRYPTION_KEY
// is missing, because the signing key is stored encrypted with it. The credential service is
// always set, so handler.Credentials() is never a nil pointer.
func newServiceTokenHandler(ctx context.Context, pool *pgxpool.Pool, userRepo *apirepository.InMemoryUserRepo, encryptionKey string, ttl, credentialTTL time.Duration) (*handlers.ServiceTokenHandler, error) {
	signer, err := auth.NewSigner(ctx, repository.NewSigningKeyRepository(pool), encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("failed to initialise service token signer: %w", err)
	}

	registry := auth.DefaultServiceRegistry()
	resolver := auth.NewBootstrapAdminResolver(bootstrapAdminID, registry)

	tokens, err := auth.NewTokenService(userRepo, resolver, registry, signer,
		repository.NewAuthCodeRepository(pool), repository.NewRedirectTargetRepository(pool), ttl)
	if err != nil {
		return nil, err
	}

	creds, err := auth.NewCredentialService(tokens, repository.NewServiceCredentialRepository(pool), credentialTTL)
	if err != nil {
		return nil, err
	}

	return handlers.NewServiceTokenHandler(tokens, signer).WithCredentials(creds), nil
}

// newAuthService returns the ManageIQ-backed auth service when manageiqURL is set, otherwise the
// default one.
func newAuthService(
	userRepo *apirepository.InMemoryUserRepo,
	tokenMgr *auth.TokenManager,
	blacklist *apirepository.DBTokenBlacklist,
	manageiqURL string,
	manageiqInsecure bool,
) auth.Service {
	if manageiqURL == "" {
		logger.Infoln("Using the default auth service")

		return auth.NewAuthService(userRepo, tokenMgr, blacklist)
	}

	logger.Infof("ManageIQ integration enabled: %s (insecure TLS: %v)\n", manageiqURL, manageiqInsecure)

	return auth.NewAuthServiceWithMIQ(userRepo, tokenMgr, blacklist, miq.NewHTTPClient(manageiqURL, manageiqInsecure))
}

// runAPIServer initializes and starts the API server with the provided configuration.
func runAPIServer(port int, accessTTL, refreshTTL time.Duration, adminUser, adminPassHash string, workerGatewayPort int, manageiqURL string, manageiqInsecure bool, serviceTokenTTL, serviceCredentialTTL time.Duration) error {
	if err := auth.ValidateServiceTokenTTL(serviceTokenTTL); err != nil {
		return err
	}

	if err := auth.ValidateServiceCredentialTTL(serviceCredentialTTL); err != nil {
		return err
	}

	secretKey, err := getOrGenerateSecretKey()
	if err != nil {
		return err
	}

	dbConfig, err := loadDBConfig()
	if err != nil {
		return err
	}

	// Use a signal-aware context so that SIGINT/SIGTERM cancel the context,
	// which stops the gateway sweeper and triggers gRPC GracefulStop.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.ConnectPool(ctx, dbConfig)
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	defer pool.Close()
	logger.Infoln("Connected to database successfully")

	opts, cleanup, err := buildAPIServerOptions(ctx, pool, secretKey, adminUser, adminPassHash, accessTTL, refreshTTL, workerGatewayPort, manageiqURL, manageiqInsecure, serviceTokenTTL, serviceCredentialTTL)
	if err != nil {
		return err
	}
	defer cleanup()

	opts.Port = port

	return apiserver.NewAPIserver(opts).Start(ctx)
}

func NewAPIServerCmd() *cobra.Command {
	var (
		port = 8080
		// TODO: ManageIQ sessions default to a 600s token TTL; the defaultAccessTokenTTL may need to be aligned when ManageIQ support is formalised.
		defaultAccessTokenTTL  = time.Minute * 15
		defaultRefreshTokenTTL = time.Hour * 24 * 1
		adminUserName          string
		adminPasswordHash      string
		manageiqURL            string
		manageiqInsecure       bool
		runtimeType            string
		workerGatewayPort      int
		serviceTokenTTL        = auth.DefaultServiceTokenTTL
		serviceCredentialTTL   = auth.DefaultServiceCredentialTTL
	)

	apiserverCmd := &cobra.Command{
		Use:   "apiserver",
		Short: "Manage AI Launchpad API server",
		Long:  `Start the AI Launchpad API server to provide REST endpoints for managing applications, services, and authentication.`,
		Example: ` # Start the API server with default settings
	 ai-services catalog apiserver --admin-password-hash <PASSWORD_HASH> --runtime podman

	 # Start the API server on a custom port
	 ai-services catalog apiserver --port 9090 --admin-password-hash <PASSWORD_HASH> --runtime podman

	 # Start with custom admin username
	 ai-services catalog apiserver --admin-username myadmin --admin-password-hash <PASSWORD_HASH> --runtime podman

	 # Start with custom token TTL settings
	 ai-services catalog apiserver --access-token-ttl 30m --refresh-token-ttl 48h --admin-password-hash <PASSWORD_HASH> --runtime podman

	 # Start with all custom settings
	 ai-services catalog apiserver --port 9090 --admin-username myadmin --admin-password-hash <PASSWORD_HASH> --access-token-ttl 30m --refresh-token-ttl 48h --runtime podman

Note:
  - Requires database connection via environment variables (DB_HOST, DB_PORT, DB_USER, DB_PASSWORD, DB_NAME)
  - AUTH_JWT_SECRET environment variable is recommended for production use`,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return common.InitAndValidateRuntimeWithPlatformCheck(runtimeType)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAPIServer(port, defaultAccessTokenTTL, defaultRefreshTokenTTL, adminUserName, adminPasswordHash, workerGatewayPort, manageiqURL, manageiqInsecure, serviceTokenTTL, serviceCredentialTTL)
		},
	}

	apiserverCmd.Flags().IntVarP(&port, "port", "p", port, "Port for the API server to listen on")
	apiserverCmd.Flags().DurationVarP(&defaultAccessTokenTTL, "access-token-ttl", "", defaultAccessTokenTTL, "Time-to-live for access tokens")
	apiserverCmd.Flags().DurationVarP(&defaultRefreshTokenTTL, "refresh-token-ttl", "", defaultRefreshTokenTTL, "Time-to-live for refresh tokens")
	apiserverCmd.Flags().DurationVar(&serviceTokenTTL, "service-token-ttl", serviceTokenTTL, "Time-to-live for service tokens (maximum 1h)")
	apiserverCmd.Flags().DurationVar(&serviceCredentialTTL, "service-credential-ttl", serviceCredentialTTL, "Lifetime of the per-deployment credential that a service such as chat trades for service tokens")
	apiserverCmd.Flags().StringVar(&adminUserName, "admin-username", "admin", "Username for the default admin user")
	apiserverCmd.Flags().StringVar(&adminPasswordHash, "admin-password-hash", "", "Precomputed hash of the password for the default admin user")
	apiserverCmd.Flags().IntVar(&workerGatewayPort, "workergateway-port", workerConstants.WorkerGatewayPort, "Port for the gRPC worker gateway (always active, default 9191)")
	apiserverCmd.Flags().StringVar(&manageiqURL, "manageiq-url", "", "ManageIQ base URL for AuthN/AuthZ, e.g. https://9.20.202.144:8443")
	apiserverCmd.Flags().BoolVar(&manageiqInsecure, "manageiq-insecure-tls", false, "Skip TLS verification for ManageIQ (self-signed certs)")
	// Hide the ManageIQ flags
	_ = apiserverCmd.Flags().MarkHidden("manageiq-url")
	_ = apiserverCmd.Flags().MarkHidden("manageiq-insecure-tls")
	common.ConfigureRuntimeFlag(apiserverCmd, &runtimeType)

	return apiserverCmd
}
