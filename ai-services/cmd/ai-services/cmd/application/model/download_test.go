package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateDownloadFlags(t *testing.T) {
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
			origTemplate, origAll := templateName, downloadAll
			t.Cleanup(func() { templateName, downloadAll = origTemplate, origAll })

			templateName, downloadAll = tt.template, tt.all

			err := validateDownloadFlags()
			if tt.wantErr {
				assert.Error(t, err)

				return
			}
			assert.NoError(t, err)
		})
	}
}
