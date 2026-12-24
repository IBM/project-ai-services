package image

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRequireTemplate(t *testing.T) {
	origTemplate := templateName
	t.Cleanup(func() { templateName = origTemplate })

	templateName = ""
	assert.Error(t, requireTemplate())

	templateName = "rag"
	assert.NoError(t, requireTemplate())
}
