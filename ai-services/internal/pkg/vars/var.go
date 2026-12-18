package vars

import (
	"regexp"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
)

var (
	// RuntimeFactory defines Global runtime factory.
	RuntimeFactory *runtime.RuntimeFactory
)

var (
	// SpyreCardAnnotationRegex -> ai-services.io/<containerName>--spyre-cards.
	SpyreCardAnnotationRegex = regexp.MustCompile(`^ai-services\.io\/([A-Za-z0-9][-A-Za-z0-9_.]*)--spyre-cards$`)
	ToolImage                = "icr.io/ai-services-cicd/tools:0.18"
	// EnableXet lets the model download use the Xet transfer backend, which is faster but buffers
	// large chunks in memory. It is off by default so downloads on small hosts are not OOM killed.
	EnableXet = false
	// AMDGPUAnnotationRegex -> ai-services.io/<containerName>--amd-gpus.
	AMDGPUAnnotationRegex = regexp.MustCompile(`^ai-services\.io\/([A-Za-z0-9][-A-Za-z0-9_.]*)--amd-gpus$`)
)

type Label string

var (
	TemplateLabel Label = "ai-services.io/template"
	VersionLabel  Label = "ai-services.io/version"
)

var (
	LparAffinityThreshold = 70
)

var (
	RetryCount    = 3
	RetryInterval = 5 * time.Second
)
