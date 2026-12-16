package application

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTemplatesCmd_RuntimeValidation(t *testing.T) {
	t.Run("missing runtime is rejected", func(t *testing.T) {
		runtimeType = ""
		err := templatesCmd.PreRunE(templatesCmd, nil)
		assert.EqualError(t, err, `required flag(s) "runtime" not set`)
	})

	t.Run("invalid runtime is rejected", func(t *testing.T) {
		runtimeType = "docker"
		err := templatesCmd.PreRunE(templatesCmd, nil)
		assert.EqualError(t, err, "invalid runtime type: docker (must be 'podman' or 'openshift'). Please specify runtime using --runtime flag")
	})

	t.Run("valid runtime is accepted", func(t *testing.T) {
		runtimeType = "podman"
		err := templatesCmd.PreRunE(templatesCmd, nil)
		assert.NoError(t, err)
	})
}
