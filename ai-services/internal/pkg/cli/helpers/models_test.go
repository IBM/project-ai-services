package helpers

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

func TestFindDownloadableModel(t *testing.T) {
	entries := []types.ModelCatalogEntry{
		{
			ID:        "ibm-granite/granite-3.3-8b-instruct",
			Providers: []types.ModelCatalogProvider{{ID: "watsonx", DeploymentType: constants.DeploymentTypeRemote}, {ID: "vllm-spyre", DeploymentType: constants.DeploymentTypeLocal}},
		},
		{
			ID:        "ibm/remote-only",
			Providers: []types.ModelCatalogProvider{{ID: "watsonx", DeploymentType: constants.DeploymentTypeRemote}},
		},
	}

	t.Run("local model, case-insensitive", func(t *testing.T) {
		got, err := FindDownloadableModel(entries, "IBM-Granite/granite-3.3-8B-instruct")
		require.NoError(t, err)
		assert.Equal(t, "ibm-granite/granite-3.3-8b-instruct", got.ID)
	})

	t.Run("remote-only model", func(t *testing.T) {
		_, err := FindDownloadableModel(entries, "ibm/remote-only")
		assert.ErrorContains(t, err, "cannot be downloaded")
	})

	t.Run("unknown model", func(t *testing.T) {
		_, err := FindDownloadableModel(entries, "nope")
		assert.ErrorContains(t, err, "not found in the catalog")
	})
}

func TestWithXetHint(t *testing.T) {
	assert.NoError(t, WithXetHint(nil))

	t.Run("OOM killed adds hint", func(t *testing.T) {
		err := WithXetHint(errors.New("container abc exited with code 137 (OOM killed)"))
		assert.ErrorContains(t, err, "OOM killed")
		assert.ErrorContains(t, err, "--disable-xet")
	})

	t.Run("other errors unchanged", func(t *testing.T) {
		orig := errors.New("No space left on device")
		assert.Equal(t, orig, WithXetHint(orig))
	})
}
