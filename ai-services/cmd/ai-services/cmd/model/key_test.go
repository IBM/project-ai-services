package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKeyGenerateCmd_RequiresModelFlag(t *testing.T) {
	cmd := newKeyGenerateCmd()
	cmd.SetArgs([]string{})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true

	err := cmd.Execute()

	assert.Error(t, err)
	assert.Contains(t, err.Error(), `required flag(s) "model" not set`)
}

func TestModelCmd_HasKeyGenerate(t *testing.T) {
	cmd, _, err := ModelCmd().Find([]string{"key", "generate"})

	assert.NoError(t, err)
	assert.Equal(t, "generate", cmd.Name())
	assert.NotNil(t, cmd.Flags().Lookup(modelFlag))
}
