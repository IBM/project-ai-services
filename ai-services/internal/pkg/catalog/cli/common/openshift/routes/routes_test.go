package routes

import (
	"testing"

	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/stretchr/testify/assert"
)

func TestLiteLLMUpstream(t *testing.T) {
	t.Run("host and port of the endpoint", func(t *testing.T) {
		t.Setenv(catalogconstants.LiteLLMEndpointEnvVar, "http://litellm:4000")

		got, err := liteLLMUpstream()

		assert.NoError(t, err)
		assert.Equal(t, "litellm:4000", got)
	})

	t.Run("unset", func(t *testing.T) {
		t.Setenv(catalogconstants.LiteLLMEndpointEnvVar, "")

		_, err := liteLLMUpstream()

		assert.Error(t, err)
	})

	t.Run("no host", func(t *testing.T) {
		t.Setenv(catalogconstants.LiteLLMEndpointEnvVar, "litellm")

		_, err := liteLLMUpstream()

		assert.Error(t, err)
	})
}
