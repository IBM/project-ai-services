package podman

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/assets"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	podmanutils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

func TestLoadTemplatePods(t *testing.T) {
	prev := vars.RuntimeFactory
	vars.RuntimeFactory = runtime.NewRuntimeFactory(runtimeTypes.RuntimeTypePodman)
	t.Cleanup(func() { vars.RuntimeFactory = prev })

	tp := templates.NewEmbedTemplateProvider(&assets.WorkerFS, "")
	pods, err := podmanutils.LoadTemplatePods(tp, workerconstants.WorkerAppTemplate, workerconstants.WorkerAppName)
	require.NoError(t, err)

	secretsToDelete, secretsToSkip := podmanutils.FetchSecretsToDelete(pods)
	volumesToDelete, volumesToSkip := podmanutils.FetchVolumesToDelete(pods)

	assert.Empty(t, secretsToDelete)
	assert.Empty(t, volumesToDelete)
	// caddy-cert-secret is only labelled when an SSL cert and key are supplied, so it is absent
	// with the default values.
	assert.ElementsMatch(t, []string{
		"podman-auth-secret",
		"worker-mtls-encryption-secret",
	}, secretsToSkip)
	assert.Contains(t, volumesToSkip, "podman-auth-secret")
	assert.Contains(t, volumesToSkip, "worker-tls")
}
