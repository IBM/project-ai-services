package podman

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/assets"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	podmanutils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

func TestLoadTemplatePods(t *testing.T) {
	prev := vars.RuntimeFactory
	vars.RuntimeFactory = runtime.NewRuntimeFactory(runtimeTypes.RuntimeTypePodman)
	t.Cleanup(func() { vars.RuntimeFactory = prev })

	tp := templates.NewEmbedTemplateProvider(&assets.CatalogFS, "")
	pods, err := podmanutils.LoadTemplatePods(tp, constants.CatalogAppTemplate, constants.CatalogAppName)
	require.NoError(t, err)

	secretsToDelete, secretsToSkip := podmanutils.FetchSecretsToDelete(pods)
	volumesToDelete, volumesToSkip := podmanutils.FetchVolumesToDelete(pods)

	assert.Empty(t, secretsToDelete)
	assert.Empty(t, volumesToDelete)
	assert.ElementsMatch(t, []string{
		"catalog-secret",
		"catalog-db-encryption-secret",
		"catalog-mtls-encryption-secret",
		"podman-auth-secret",
		"catalog-db-secret",
		"litellm-secret",
		"litellm-db-secret",
	}, secretsToSkip)
	assert.Contains(t, volumesToSkip, "podman-auth-secret")
	assert.Contains(t, volumesToSkip, "catalog-caddy-cert-secret")
}
