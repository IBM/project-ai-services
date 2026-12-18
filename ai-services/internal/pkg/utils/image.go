package utils

import "regexp"

// DefaultImageTag is the moving tag CI publishes for every image built from the main branch.
const DefaultImageTag = "main"

// untaggedImageRef matches an `image:` value that points at an image of this project's
// registries and carries no tag, e.g. `image: icr.io/ai-services-cicd/caddy`.
var untaggedImageRef = regexp.MustCompile(
	`(?m)^(\s*(?:-\s+)?image:\s*["']?)(icr\.io/ai-services(?:-cicd)?/[a-z0-9][a-z0-9._-]*)(["']?\s*(?:#.*)?)$`,
)

// DefaultImageTags appends ":main" to untagged image references of this project's registries
// in values data.
//
// The values.yaml files in the repository do not pin tags for images built from this repo.
// `make bin` resolves and embeds the exact content-addressed tags at build time. A plain
// `go build` or `go run` does not, so those references fall back to the moving main tag
// instead of the registry's non-existent "latest".
func DefaultImageTags(data []byte) []byte {
	return untaggedImageRef.ReplaceAll(data, []byte("${1}${2}:"+DefaultImageTag+"${3}"))
}
