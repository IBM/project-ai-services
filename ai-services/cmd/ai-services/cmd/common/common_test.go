package common

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

func TestInitAndValidateRuntime(t *testing.T) {
	t.Run("empty runtime returns required flag error", func(t *testing.T) {
		err := InitAndValidateRuntime("")
		assert.EqualError(t, err, `required flag(s) "runtime" not set`)
	})

	t.Run("invalid runtime returns invalid runtime type error", func(t *testing.T) {
		err := InitAndValidateRuntime("docker")
		assert.EqualError(t, err, "invalid runtime type: docker (must be 'podman' or 'openshift'). Please specify runtime using --runtime flag")
	})

	t.Run("valid podman runtime succeeds", func(t *testing.T) {
		err := InitAndValidateRuntime("podman")
		assert.NoError(t, err)
		assert.Equal(t, types.RuntimeTypePodman, vars.RuntimeFactory.GetRuntimeType())
	})

	t.Run("valid openshift runtime succeeds", func(t *testing.T) {
		err := InitAndValidateRuntime("openshift")
		assert.NoError(t, err)
		assert.Equal(t, types.RuntimeTypeOpenShift, vars.RuntimeFactory.GetRuntimeType())
	})
}
