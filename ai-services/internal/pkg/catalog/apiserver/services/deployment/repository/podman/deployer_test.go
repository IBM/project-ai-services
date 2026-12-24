package podman

import (
	"context"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/runtime/mock"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
)

// A route name built from a deploy-time value cannot be seen by the bundle validator, so
// deployPodTemplate must refuse a reserved name after rendering and before creating any pod.
func TestDeployPodTemplate_RejectsReservedRouteFromValue(t *testing.T) {
	const podTemplate = `apiVersion: v1
kind: Pod
metadata:
  name: my-app
  annotations:
    ai-services.io/routes: "8080:{{ .Values.routeName }}:api"
spec:
  containers:
    - name: app
      image: example/app:latest
`

	tmpl := template.Must(template.New("pod.yaml.tmpl").Parse(podTemplate))
	rt := mock.New(types.RuntimeTypePodman)
	d := &PodmanDeployer{runtime: rt}
	ctx := context.Background()

	_, _, _, err := d.deployPodTemplate(ctx, "pod.yaml.tmpl", map[string]*template.Template{"pod.yaml.tmpl": tmpl},
		map[string]any{"Values": map[string]any{"routeName": "Model-Gateway"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reserved")

	pods, err := rt.ListPods(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, pods, "no pod may be created when a reserved route name is declared")
}
