package helm

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/worker/payload"
)

func TestWithNamespaceLabels(t *testing.T) {
	labels := map[string]string{"ai-services.io/application-namespace": "true"}

	t.Run("remote manager carries the labels", func(t *testing.T) {
		m, ok := NewRemoteHelmManager(nil, "ns", WithNamespaceLabels(labels)).(*RemoteHelmManager)
		require.True(t, ok)
		assert.Equal(t, labels, m.namespaceLabels)
	})

	t.Run("local manager carries the labels", func(t *testing.T) {
		m, ok := NewLocalHelmManager("ns", WithNamespaceLabels(labels)).(*LocalHelmManager)
		require.True(t, ok)
		assert.Equal(t, labels, m.namespaceLabels)
	})

	t.Run("no labels by default, so other namespaces are never labeled", func(t *testing.T) {
		r, ok := NewRemoteHelmManager(nil, "ns").(*RemoteHelmManager)
		require.True(t, ok)
		assert.Empty(t, r.namespaceLabels)

		l, ok := NewLocalHelmManager("ns").(*LocalHelmManager)
		require.True(t, ok)
		assert.Empty(t, l.namespaceLabels)
	})
}

func TestHelmInstallPayloadNamespaceLabels(t *testing.T) {
	labels := map[string]string{"ai-services.io/application-namespace": "true"}

	t.Run("labels survive the wire round trip", func(t *testing.T) {
		b, err := json.Marshal(payload.HelmInstall{Release: "r", Namespace: "ns", NamespaceLabels: labels})
		require.NoError(t, err)

		var got payload.HelmInstall
		require.NoError(t, json.Unmarshal(b, &got))
		assert.Equal(t, labels, got.NamespaceLabels)
	})

	t.Run("the field is absent without labels, so the payload is unchanged", func(t *testing.T) {
		b, err := json.Marshal(payload.HelmInstall{Release: "r", Namespace: "ns"})
		require.NoError(t, err)
		assert.NotContains(t, string(b), "namespace_labels")
	})
}
