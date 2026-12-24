package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

// ErrRouteNotFound is returned when a route is not found in Caddy.
var ErrRouteNotFound = errors.New("route not found")

// ErrRouteAlreadyExists is returned when registering a route with an @id that already exists.
var ErrRouteAlreadyExists = errors.New("route already exists")

// caddyManager implements ProxyManager interface for Caddy.
type caddyManager struct {
	httpClient *resty.Client
	adminURL   string
	serverName string
}

const (
	Timeout          = 10 * time.Second
	RetryCount       = 3
	RetryWaitTime    = 1 * time.Second
	RetryMaxWaitTime = 5 * time.Second
)

// NewCaddyManager creates a new Caddy proxy manager.
func NewCaddyManager(adminURL, serverName string) ProxyManager {
	httpClient := resty.New().
		SetTimeout(Timeout).
		SetRetryCount(RetryCount).
		SetRetryWaitTime(RetryWaitTime).
		SetRetryMaxWaitTime(RetryMaxWaitTime)

	return &caddyManager{
		httpClient: httpClient,
		adminURL:   adminURL,
		serverName: serverName,
	}
}

// GetCaddyProxyManager retrieves the Caddy admin URL from environment and creates a ProxyManager.
func GetCaddyProxyManager() (ProxyManager, error) {
	adminURL := utils.GetEnv(CaddyAdminURLEnvVar, "")
	if adminURL == "" {
		return nil, fmt.Errorf("%s environment variable not set", CaddyAdminURLEnvVar)
	}

	return NewCaddyManager(adminURL, constants.CaddyServerName), nil
}

// HealthCheck verifies Caddy is running and accessible.
func (c *caddyManager) HealthCheck(ctx context.Context) error {
	url, err := url.JoinPath(c.adminURL, "config")
	if err != nil {
		return err
	}
	resp, err := c.httpClient.R().SetContext(ctx).Get(url)

	if err != nil {
		return fmt.Errorf("failed to connect to Caddy admin API: %w", err)
	}

	if resp.StatusCode() != http.StatusOK {
		return fmt.Errorf("caddy admin API returned status %d", resp.StatusCode())
	}

	return nil
}

// RegisterRoute registers a route with Caddy and returns its external URL.
// DOMAIN_SUFFIX and CADDY_HTTPS_PORT are read from the local environment —
// the same machine that is running this Caddy instance — so the domain and
// URL are always correct regardless of whether this is the catalog or a
// remote worker. Route.Domain carries the subdomain; the full hostname is
// built as "<route.Domain>.<DOMAIN_SUFFIX>".
func (c *caddyManager) RegisterRoute(ctx context.Context, route Route) (string, error) {
	if route.ID == "" {
		return "", fmt.Errorf("cannot register route: route ID is empty")
	}

	if route.Domain == "" {
		return "", fmt.Errorf("cannot register route %s: domain/subdomain is empty", route.ID)
	}

	domainSuffix := utils.GetEnv(DomainSuffixEnvVar, "")
	if domainSuffix == "" {
		return "", fmt.Errorf("cannot register route %s: %s environment variable not set", route.ID, DomainSuffixEnvVar)
	}

	domain := route.Domain + "." + domainSuffix

	routeConfig := map[string]any{
		"@id":   route.ID,
		"match": []map[string]any{{"host": []string{domain}}},
		"handle": []map[string]any{{
			"handler":   "reverse_proxy",
			"upstreams": []map[string]any{{"dial": route.Upstream}},
		}},
		"terminal": route.Terminal,
	}

	if err := c.createRouteIfNotExists(ctx, c.serverName, route.ID, routeConfig, false); err != nil {
		return "", err
	}

	httpsPort := utils.GetEnv(CaddyHTTPSPortEnvVar, DefaultHTTPSPort)

	return buildExternalURL(domain, httpsPort), nil
}

// Helper to append a new route to the given server's route array.
func (c *caddyManager) createRoute(ctx context.Context, serverName string, routeConfig map[string]any) error {
	routeURL, err := url.JoinPath(c.adminURL, "config", "apps", "http", "servers", serverName, "routes")
	if err != nil {
		return err
	}

	resp, err := c.httpClient.R().
		SetContext(ctx).
		SetHeader("Content-Type", "application/json").
		SetBody(routeConfig).
		Post(routeURL)
	if err != nil {
		return fmt.Errorf("failed to create route on server %s: %w", serverName, err)
	}
	if resp.StatusCode() != http.StatusOK && resp.StatusCode() != http.StatusCreated {
		return fmt.Errorf("caddy returned status %d on creation for server %s: %s", resp.StatusCode(), serverName, resp.String())
	}

	return nil
}

// createRouteIfNotExists checks if routeID already exists in Caddy.
// If allowExisting is false and the route exists, it returns ErrRouteAlreadyExists to prevent route collision/squatting.
// If allowExisting is true and the route exists, it logs and returns nil (idempotent no-op for internal routes).
// If the route does not exist (404), it creates the route on serverName.
func (c *caddyManager) createRouteIfNotExists(ctx context.Context, serverName, routeID string, routeConfig map[string]any, allowExisting bool) error {
	if err := c.HealthCheck(ctx); err != nil {
		return fmt.Errorf("caddy health check failed: %w", err)
	}

	idURL, err := url.JoinPath(c.adminURL, "id", routeID)
	if err != nil {
		return err
	}

	checkResp, err := c.httpClient.R().SetContext(ctx).Get(idURL)
	if err != nil {
		return fmt.Errorf("failed to check route existence: %w", err)
	}

	switch checkResp.StatusCode() {
	case http.StatusOK:
		if !allowExisting {
			logger.WarningfCtx(ctx, "Route %s already exists, rejecting registration to prevent route collision/squatting\n", routeID)

			return fmt.Errorf("%w: %s", ErrRouteAlreadyExists, routeID)
		}
		logger.DebugfCtx(ctx, "Route %s already exists, skipping registration\n", routeID)

		return nil
	case http.StatusNotFound:
		return c.createRoute(ctx, serverName, routeConfig)
	default:
		// Caddy could not answer; creating now could duplicate an existing @id.
		return fmt.Errorf("failed to check route existence: caddy returned status %d for route %s: %s", checkResp.StatusCode(), routeID, checkResp.String())
	}
}

// RegisterIngressRoute registers a path-based route on the private mTLS ingress
// server: match PathPrefix, strip it, reverse-proxy to Upstream.
func (c *caddyManager) RegisterIngressRoute(ctx context.Context, route IngressRoute) error {
	if route.ID == "" {
		return fmt.Errorf("cannot register ingress route: route ID is empty")
	}
	if route.PathPrefix == "" {
		return fmt.Errorf("cannot register ingress route %s: path prefix is empty", route.ID)
	}
	if route.Upstream == "" {
		return fmt.Errorf("cannot register ingress route %s: upstream is empty", route.ID)
	}

	prefix := strings.TrimRight(route.PathPrefix, "/")

	var matchers []map[string]any
	if len(route.AllowedRules) > 0 {
		matchers = make([]map[string]any, 0, len(route.AllowedRules))
		for _, rule := range route.AllowedRules {
			relPath := "/" + strings.TrimLeft(rule.Path, "/")
			fullPath := prefix + relPath
			m := map[string]any{
				"path": []string{fullPath},
			}
			if rule.Method != "" {
				m["method"] = []string{strings.ToUpper(rule.Method)}
			}
			matchers = append(matchers, m)
		}
	} else {
		matchers = []map[string]any{{"path": []string{prefix, prefix + "/*"}}}
	}

	routeConfig := map[string]any{
		"@id":   route.ID,
		"match": matchers,
		"handle": []map[string]any{
			{"handler": "rewrite", "strip_path_prefix": prefix},
			{
				"handler":   "reverse_proxy",
				"upstreams": []map[string]any{{"dial": route.Upstream}},
			},
		},
		"terminal": route.Terminal,
	}

	return c.createRouteIfNotExists(ctx, CaddyIngressServerName, route.ID, routeConfig, true)
}

// RegisterEgressRoute registers a route on the private egress server: match
// PathPrefix (kept, not stripped) and reverse-proxy to DialUpstream over mTLS.
func (c *caddyManager) RegisterEgressRoute(ctx context.Context, route EgressRoute) error {
	if route.ID == "" {
		return fmt.Errorf("cannot register egress route: route ID is empty")
	}
	if route.PathPrefix == "" {
		return fmt.Errorf("cannot register egress route %s: path prefix is empty", route.ID)
	}
	if route.DialUpstream == "" {
		return fmt.Errorf("cannot register egress route %s: dial upstream is empty", route.ID)
	}
	if route.ClientCertPath == "" || route.EncryptedClientKeyPath == "" || route.SecretFilePath == "" || route.TrustedCACertPath == "" {
		return fmt.Errorf("cannot register egress route %s: client cert, encrypted client key, secret file and trusted CA paths are required", route.ID)
	}

	// The client certificate is supplied by the encrypted_mtls transport, so the
	// tls block carries only the trusted CA and server name.
	tlsConfig := map[string]any{
		"ca": map[string]any{
			"provider":  "file",
			"pem_files": []string{route.TrustedCACertPath},
		},
	}
	if route.ServerName != "" {
		tlsConfig["server_name"] = route.ServerName
	}

	prefix := strings.TrimRight(route.PathPrefix, "/")

	proxyHandler := map[string]any{
		"handler": "reverse_proxy",
		"transport": map[string]any{
			"protocol":                  "encrypted_mtls",
			"client_cert_file":          route.ClientCertPath,
			"encrypted_client_key_file": route.EncryptedClientKeyPath,
			"secret_file":               route.SecretFilePath,
			"tls":                       tlsConfig,
		},
		"upstreams": []map[string]any{{"dial": route.DialUpstream}},
	}
	if route.ServerName != "" {
		// A server that verifies client certificates rejects (HTTP 421) a request whose Host
		// differs from the TLS server name, so send the server name as Host.
		proxyHandler["headers"] = map[string]any{
			"request": map[string]any{"set": map[string][]string{"Host": {route.ServerName}}},
		}
	}

	routeConfig := map[string]any{
		"@id":    route.ID,
		"match":  []map[string]any{{"path": []string{prefix, prefix + "/*"}}},
		"handle": []map[string]any{proxyHandler},
	}

	return c.createRouteIfNotExists(ctx, CaddyEgressServerName, route.ID, routeConfig, true)
}

// extractDomainFromRoute extracts the domain from a Caddy route configuration.
// Returns the domain or an error if extraction fails.
func extractDomainFromRoute(rawRoute map[string]any) (string, error) {
	matches, ok := rawRoute["match"].([]any)
	if !ok || len(matches) == 0 {
		return "", errors.New("missing or empty 'match' field in route")
	}

	firstMatch, ok := matches[0].(map[string]any)
	if !ok {
		return "", errors.New("invalid match format in route")
	}

	hosts, ok := firstMatch["host"].([]any)
	if !ok || len(hosts) == 0 {
		return "", errors.New("missing or empty 'host' field in route")
	}

	domain, ok := hosts[0].(string)
	if !ok || domain == "" {
		return "", errors.New("invalid or empty domain in route")
	}

	return domain, nil
}

// isPathOnlyRoute reports whether the route's first matcher has a non-empty
// "path" and no "host".
func isPathOnlyRoute(rawRoute map[string]any) bool {
	matches, ok := rawRoute["match"].([]any)
	if !ok || len(matches) == 0 {
		return false
	}

	first, ok := matches[0].(map[string]any)
	if !ok {
		return false
	}

	paths, hasPath := first["path"].([]any)
	_, hasHost := first["host"]

	return hasPath && len(paths) > 0 && !hasHost
}

// GetRouteByID retrieves a specific route by its ID from Caddy.
func (c *caddyManager) GetRouteByID(ctx context.Context, routeID string) (*Route, error) {
	idURL, err := url.JoinPath(c.adminURL, "id", routeID)
	if err != nil {
		return nil, fmt.Errorf("failed to build route ID URL: %w", err)
	}

	var rawRoute map[string]any
	resp, err := c.httpClient.R().
		SetContext(ctx).
		SetResult(&rawRoute).
		Get(idURL)
	if err != nil {
		return nil, fmt.Errorf("failed to query route %s: %w", routeID, err)
	}

	if resp.StatusCode() == http.StatusNotFound {
		return nil, fmt.Errorf("route %s not found", routeID)
	}

	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("caddy returned status %d for route %s", resp.StatusCode(), routeID)
	}

	// Private ingress/egress routes match on path, not host: there is no domain
	// or external URL to report.
	if isPathOnlyRoute(rawRoute) {
		return &Route{ID: routeID}, nil
	}

	domain, err := extractDomainFromRoute(rawRoute)
	if err != nil {
		return nil, fmt.Errorf("failed to extract domain from route %s: %w", routeID, err)
	}

	httpsPort := utils.GetEnv(CaddyHTTPSPortEnvVar, DefaultHTTPSPort)

	return &Route{
		ID:          routeID,
		Domain:      domain,
		ExternalURL: buildExternalURL(domain, httpsPort),
	}, nil
}

// UnregisterRoute removes a route from Caddy by its ID.
// Returns ErrRouteNotFound if the route doesn't exist (404), nil if successfully deleted (200).
func (c *caddyManager) UnregisterRoute(ctx context.Context, routeID string) error {
	if routeID == "" {
		return fmt.Errorf("route ID cannot be empty")
	}

	idURL, err := url.JoinPath(c.adminURL, "id", routeID)
	if err != nil {
		return err
	}

	resp, err := c.httpClient.R().SetContext(ctx).Delete(idURL)
	if err != nil {
		return fmt.Errorf("failed to unregister route: %w", err)
	}

	// Handle different status codes
	switch resp.StatusCode() {
	case http.StatusOK:
		return nil // Successfully deleted
	case http.StatusNotFound:
		return ErrRouteNotFound // Route doesn't exist
	default:
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode(), resp.String())
	}
}

// RegisterRoutesForAppAndReturn registers routes for an application with Caddy
// proxy and returns the built routes.
// RegisterRoute reads DOMAIN_SUFFIX and CADDY_HTTPS_PORT from the process
// environment to build the external URL — set by the pod template (in-pod) or
// by RegisterCatalogRoutes before calling this function (configure-CLI).
func RegisterRoutesForAppAndReturn(
	ctx context.Context,
	appName string,
	proxyManager ProxyManager,
	routesAnnotation string,
	servicePodName string,
) ([]Route, error) {
	routes, err := BuildRoutesFromAnnotation(routesAnnotation, servicePodName)
	if err != nil {
		return nil, fmt.Errorf("failed to build routes: %w", err)
	}

	// Register each route with Caddy.
	// RegisterRoute returns the fully-qualified ExternalURL, reading
	// CADDY_HTTPS_PORT from the process env (set by the pod template,
	// or temporarily set by RegisterCatalogRoutes).
	var registrationErrors []error
	for i := range routes {
		externalURL, err := proxyManager.RegisterRoute(ctx, routes[i])
		if err != nil {
			registrationErrors = append(registrationErrors, fmt.Errorf("route %s: %w", routes[i].ID, err))

			continue
		}

		routes[i].ExternalURL = externalURL
	}

	// Return error if any routes failed to register
	if len(registrationErrors) > 0 {
		return nil, fmt.Errorf("failed to register %d route(s): %w", len(registrationErrors), errors.Join(registrationErrors...))
	}

	return routes, nil
}

// UnregisterRoutesFromEndpoints unregisters Caddy routes by reconstructing route IDs from endpoints.
// Uses a map to collect unique route IDs before unregistering (similar to volume/secret deletion pattern).
//
// Parameters:
//   - proxyManager: ProxyManager instance for route operations (reuse to avoid creating multiple instances)
//   - endpoints: List of endpoint objects containing URLs (e.g., [{"type":"ui", "url":"https://digitize-ui-abc123.example.com:443"}])
//   - instanceType: Type of instance (e.g., "service" or "component")
//   - instanceID: ID of the service or component
//
// Returns:
//   - error: nil if all routes were unregistered successfully, error otherwise
func UnregisterRoutesFromEndpoints(
	ctx context.Context,
	proxyManager ProxyManager,
	endpoints []map[string]any,
	instanceType string,
	instanceID string,
) error {
	if len(endpoints) == 0 {
		return nil
	}

	routesToUnregister := extractRouteIDsFromEndpoints(endpoints)

	if len(routesToUnregister) == 0 {
		logger.InfofCtx(ctx, "%s %s: no routes found to unregister", instanceType, instanceID)

		return nil
	}

	logger.InfofCtx(ctx, "Unregistering %d route(s) for %s %s", len(routesToUnregister), instanceType, instanceID)

	return unregisterRoutes(ctx, proxyManager, routesToUnregister, instanceType, instanceID)
}

// extractRouteIDsFromEndpoints extracts unique route IDs from endpoints.
func extractRouteIDsFromEndpoints(endpoints []map[string]any) map[string]bool {
	if len(endpoints) == 0 {
		return nil
	}

	routesToUnregister := make(map[string]bool)

	for _, endpoint := range endpoints {
		// Skip internal routes as they are not registered with Caddy
		if endpointType, ok := endpoint["type"].(string); ok && endpointType == "internal" {
			continue
		}

		urlStr, ok := endpoint["url"].(string)
		if !ok {
			continue
		}

		parsedURL, err := url.Parse(urlStr)
		if err != nil {
			logger.Warningf("Failed to parse endpoint URL %s: %v", urlStr, err)

			continue
		}

		hostname := parsedURL.Hostname()
		parts := strings.Split(hostname, ".")
		if len(parts) == 0 {
			logger.Warningf("Invalid hostname format in URL %s: no subdomain found", urlStr)

			continue
		}

		routeID := parts[0]
		if routeID != "" {
			routesToUnregister[routeID] = true
		}
	}

	return routesToUnregister
}

// unregisterRoutes unregisterroutes and returns error if any fail.
func unregisterRoutes(ctx context.Context, proxyManager ProxyManager, routeIDs map[string]bool, instanceType, instanceID string) error {
	var failedRoutes []string

	for routeID := range routeIDs {
		// Platform routes (model gateway, catalog) are registered once at install time and are
		// never owned by an application, so they must never be removed on its behalf.
		if isReservedRouteName(routeID) {
			logger.WarningfCtx(ctx, "%s %s: Not unregistering reserved platform route %s", instanceType, instanceID, routeID)

			continue
		}

		if err := proxyManager.UnregisterRoute(ctx, routeID); err == nil {
			logger.InfofCtx(ctx, "%s %s: Successfully unregistered route: %s", instanceType, instanceID, routeID)
		} else if errors.Is(err, ErrRouteNotFound) {
			logger.InfofCtx(ctx, "%s %s: Route not configured for %s (already unregistered)", instanceType, instanceID, routeID)
		} else {
			logger.ErrorfCtx(ctx, "%s %s: Error unregistering route %s: %v", instanceType, instanceID, routeID, err)
			failedRoutes = append(failedRoutes, routeID)
		}
	}

	if len(failedRoutes) > 0 {
		return fmt.Errorf("failed to unregister %d route(s): %v", len(failedRoutes), failedRoutes)
	}

	return nil
}

// buildExternalURL constructs the HTTPS URL for a route domain and port.
// Port is omitted when it equals the default HTTPS port (443).
func buildExternalURL(domain, httpsPort string) string {
	if httpsPort == DefaultHTTPSPort {
		return fmt.Sprintf("https://%s", domain)
	}

	return fmt.Sprintf("https://%s:%s", domain, httpsPort)
}

// Made with Bob
