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
	// ToolImage is the tools image. `make bin` overrides it with the content-addressed tag via
	// -ldflags -X; a plain go build uses the moving main tag.
	ToolImage = "icr.io/ai-services-cicd/tools:main"
	// DisableXet turns off the Xet transfer backend in the model download. Xet is faster but buffers
	// large chunks in memory, so hosts with little free memory can have the download OOM killed.
	DisableXet = false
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
