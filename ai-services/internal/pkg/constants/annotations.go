package constants

const (
	ApplicationAnnotationKey = "ai-services.io/application"
	ModelAnnotationKey       = "ai-services.io/model"
	PodStartAnnotationkey    = "ai-services.io/start"
	PodPortsAnnotationKey    = "ai-services.io/ports"
	PodRoutesAnnotationKey   = "ai-services.io/routes"
	ApplicationTemplateKey   = "ai-services.io/template"
	PrerequisiteLabelKey     = "ai-services.io/prerequisite"
	ComponentLabelKey        = "ai-services.io/component-type"
	EndpointTypeLabelKey     = "ai-services.io/endpoint-type"
	PodComponentKey          = "ai-services.io/component"

	// ApplicationNamespaceLabelKey labels the namespaces application services run in. The
	// NetworkPolicies of the catalog and worker charts admit traffic from the namespaces that
	// carry it with ApplicationNamespaceLabelValue, so the charts must use the same key and value.
	ApplicationNamespaceLabelKey   = "ai-services.io/application-namespace"
	ApplicationNamespaceLabelValue = "true"
)
