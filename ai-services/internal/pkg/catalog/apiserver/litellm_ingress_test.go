package apiserver

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLiteLLMUpstream(t *testing.T) {
	t.Run("host and port of the endpoint", func(t *testing.T) {
		t.Setenv(liteLLMEndpointEnvVar, "http://litellm:4000")

		got, err := liteLLMUpstream()

		assert.NoError(t, err)
		assert.Equal(t, "litellm:4000", got)
	})

	t.Run("unset", func(t *testing.T) {
		t.Setenv(liteLLMEndpointEnvVar, "")

		_, err := liteLLMUpstream()

		assert.Error(t, err)
	})

	t.Run("no host", func(t *testing.T) {
		t.Setenv(liteLLMEndpointEnvVar, "litellm")

		_, err := liteLLMUpstream()

		assert.Error(t, err)
	})
}
