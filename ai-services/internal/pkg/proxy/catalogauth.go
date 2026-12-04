package proxy

// CatalogAuthRules are the only catalog endpoints a remote worker may reach over the control
// plane's private ingress. Every other method and path under the catalog-auth prefix is not
// matched and returns 404. Both the Podman and the OpenShift control plane expose exactly these.
var CatalogAuthRules = []RouteRule{
	{Method: "GET", Path: "/.well-known/jwks.json"},
	{Method: "POST", Path: "/api/v1/auth/code/exchange"},
	{Method: "POST", Path: "/api/v1/auth/service-credential/token"},
}
