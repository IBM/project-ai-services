package utils

import "testing"

func TestDefaultImageTags(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"untagged cicd image", "image: icr.io/ai-services-cicd/caddy\n", "image: icr.io/ai-services-cicd/caddy:main\n"},
		{"untagged production image", "image: icr.io/ai-services/caddy\n", "image: icr.io/ai-services/caddy:main\n"},
		{"indented key", "backend:\n  image: icr.io/ai-services-cicd/ai-services-mcp\n", "backend:\n  image: icr.io/ai-services-cicd/ai-services-mcp:main\n"},
		{"quoted", "image: \"icr.io/ai-services-cicd/litellm\"\n", "image: \"icr.io/ai-services-cicd/litellm:main\"\n"},
		{"list item", "- image: icr.io/ai-services-cicd/postgres\n", "- image: icr.io/ai-services-cicd/postgres:main\n"},
		{"trailing comment", "image: icr.io/ai-services-cicd/caddy # proxy\n", "image: icr.io/ai-services-cicd/caddy:main # proxy\n"},
		{"already tagged", "image: icr.io/ai-services-cicd/caddy:main-0123456789ab\n", "image: icr.io/ai-services-cicd/caddy:main-0123456789ab\n"},
		{"pinned external tag", "image: icr.io/ai-services-cicd/opensearch:3.10.1-ppc64le-11\n", "image: icr.io/ai-services-cicd/opensearch:3.10.1-ppc64le-11\n"},
		{"digest reference", "image: icr.io/ai-services-cicd/caddy@sha256:abc\n", "image: icr.io/ai-services-cicd/caddy@sha256:abc\n"},
		{"other registry", "image: icr.io/ppc64le-oss/vllm-ppc64le\n", "image: icr.io/ppc64le-oss/vllm-ppc64le\n"},
		{"name that merely contains the registry", "image: example.com/icr.io/ai-services-cicd/caddy\n", "image: example.com/icr.io/ai-services-cicd/caddy\n"},
		{"not an image key", "name: icr.io/ai-services-cicd/caddy\n", "name: icr.io/ai-services-cicd/caddy\n"},
		{"ai-services is not ai-services-mcp", "image: icr.io/ai-services-cicd/ai-services\nimage: icr.io/ai-services-cicd/ai-services-mcp\n",
			"image: icr.io/ai-services-cicd/ai-services:main\nimage: icr.io/ai-services-cicd/ai-services-mcp:main\n"},
		{"no trailing newline", "image: icr.io/ai-services-cicd/caddy", "image: icr.io/ai-services-cicd/caddy:main"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(DefaultImageTags([]byte(tc.in))); got != tc.want {
				t.Errorf("DefaultImageTags(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
