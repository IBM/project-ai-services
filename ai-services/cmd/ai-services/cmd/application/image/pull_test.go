package image

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidatePullFlags(t *testing.T) {
	tests := []struct {
		name     string
		template string
		all      bool
		wantErr  bool
	}{
		{name: "template only", template: "rag"},
		{name: "all only", all: true},
		{name: "neither", wantErr: true},
		{name: "both", template: "rag", all: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origTemplate, origAll := templateName, pullAll
			t.Cleanup(func() { templateName, pullAll = origTemplate, origAll })

			templateName, pullAll = tt.template, tt.all

			err := validatePullFlags()
			if tt.wantErr {
				assert.Error(t, err)

				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestRequireTemplate(t *testing.T) {
	origTemplate := templateName
	t.Cleanup(func() { templateName = origTemplate })

	templateName = ""
	assert.Error(t, requireTemplate())

	templateName = "rag"
	assert.NoError(t, requireTemplate())
}
