package proxy

import (
	"fmt"
	"slices"
	"strings"

	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

// subdomainPartIndex is the position of the subdomain in a "port:subdomain:type" route entry.
const subdomainPartIndex = 1

// reservedRouteNames are the Caddy route IDs owned by the platform: the public route names
// (first hostname label) and the private ingress and egress route IDs. Caddy route IDs share
// one namespace and an application route uses its subdomain as its ID, so an application
// template must never declare any of them: the platform registers them once at install time,
// and an application claiming one could take over or delete a platform route.
var reservedRouteNames = []string{
	catalogconstants.ModelGatewayRouteID,
	catalogconstants.CatalogAPIRouteID,
	catalogconstants.CatalogUIRouteID,
	workerconstants.LiteLLMIngressRouteID,
	workerconstants.LiteLLMEgressRouteID,
	workerconstants.CatalogIngressRouteID,
	workerconstants.CatalogEgressRouteID,
}

// isReservedRouteName reports whether name is a route name owned by the platform.
func isReservedRouteName(name string) bool {
	return slices.Contains(reservedRouteNames, strings.ToLower(strings.TrimSpace(name)))
}

// routeSubdomain returns the trimmed subdomain of a "port:subdomain:type" route entry.
// It is lenient: only the presence of the subdomain part is checked, not the full format.
func routeSubdomain(entry string) (string, bool) {
	parts := strings.Split(entry, ":")
	if len(parts) <= subdomainPartIndex {
		return "", false
	}

	return strings.TrimSpace(parts[subdomainPartIndex]), true
}

// ValidateRoutes returns an error when a routes annotation ("port:subdomain:type, ...")
// declares a subdomain reserved for the platform. Entries are read leniently (only the
// subdomain is inspected) so it also works on annotations rendered with empty template values.
func ValidateRoutes(routesAnnotation string) error {
	for _, entry := range strings.Split(routesAnnotation, ",") {
		subdomain, ok := routeSubdomain(entry)
		if ok && isReservedRouteName(subdomain) {
			return fmt.Errorf("route name %q is reserved for the platform and cannot be used in ai-services.io/routes", strings.ToLower(subdomain))
		}
	}

	return nil
}

// RouteEntryParts represents the parsed components of a route entry.
type RouteEntryParts struct {
	Port      string
	Subdomain string
	Type      string
}

// ParseRouteEntry parses a single route entry string in the format "port:subdomain:type".
// Returns the parsed parts or an error if the format is invalid.
func ParseRouteEntry(routeEntry string) (*RouteEntryParts, error) {
	const expectedParts = 3

	routeEntry = strings.TrimSpace(routeEntry)
	if routeEntry == "" {
		return nil, fmt.Errorf("route entry is empty")
	}

	// Split by colon
	parts := strings.Split(routeEntry, ":")
	if len(parts) != expectedParts {
		return nil, fmt.Errorf("invalid route format '%s': expected 'port:subdomain:type', got %d parts", routeEntry, len(parts))
	}

	port := strings.TrimSpace(parts[0])
	subdomain, _ := routeSubdomain(routeEntry)
	routeType := strings.ToLower(strings.TrimSpace(parts[2]))

	if port == "" {
		return nil, fmt.Errorf("invalid route '%s': port cannot be empty", routeEntry)
	}
	if subdomain == "" {
		return nil, fmt.Errorf("invalid route '%s': subdomain cannot be empty", routeEntry)
	}
	if routeType == "" {
		return nil, fmt.Errorf("invalid route '%s': type cannot be empty", routeEntry)
	}

	return &RouteEntryParts{
		Port:      port,
		Subdomain: subdomain,
		Type:      routeType,
	}, nil
}

// BuildRoutesFromAnnotation parses a routes annotation string and builds Route objects.
// The annotation format is: "port:subdomain:type, port:subdomain:type, ...".
// Example: "8081:catalog-ui:ui, 8080:catalog-api:api".
// Domain is set to the subdomain (e.g. "catalog-api"). RegisterRoute appends
// DOMAIN_SUFFIX from the local environment to form the full hostname, so the
// catalog and every remote worker each use their own domain suffix.
func BuildRoutesFromAnnotation(routesAnnotation, podName string) ([]Route, error) {
	if routesAnnotation == "" {
		return nil, nil
	}

	routes := []Route{}

	for _, r := range strings.Split(routesAnnotation, ",") {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}

		parts, err := ParseRouteEntry(r)
		if err != nil {
			return nil, err
		}

		route := Route{
			ID:       parts.Subdomain,
			Domain:   parts.Subdomain,
			Upstream: fmt.Sprintf("%s:%s", podName, parts.Port),
			Terminal: true,
			Type:     parts.Type,
		}
		routes = append(routes, route)
	}

	return routes, nil
}

// FindCaddyPodNameFromTemplates finds the Caddy pod name by looking for the pod with component=proxy label in templates.
func FindCaddyPodNameFromTemplates(tp templates.Template, appTemplateName, catalogAppName string, argParams map[string]string) (string, error) {
	// Load all templates
	tmpls, err := tp.LoadAllTemplates(appTemplateName)
	if err != nil {
		return "", fmt.Errorf("failed to load templates: %w", err)
	}

	// Loop through all templates to find the Caddy pod
	for templateName := range tmpls {
		podSpec, err := tp.LoadPodTemplateWithValues(appTemplateName, templateName, catalogAppName, nil, argParams)
		if err != nil {
			return "", fmt.Errorf("failed to load template %s: %w", templateName, err)
		}

		// Check if this is the Caddy pod (component=proxy label)
		if podSpec.Labels != nil {
			if component, ok := podSpec.Labels["ai-services.io/component"]; ok && component == "proxy" {
				return podSpec.Name, nil
			}
		}
	}

	return "", fmt.Errorf("no Caddy pod found with component=proxy label in templates")
}

// Made with Bob
