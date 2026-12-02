package routes

import (
	"context"
	"errors"
	"testing"

	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingProxy struct {
	proxy.ProxyManager
	egress []proxy.EgressRoute
	errs   []error // returned in order, then nil
}

func (r *recordingProxy) RegisterEgressRoute(_ context.Context, route proxy.EgressRoute) error {
	r.egress = append(r.egress, route)
	if len(r.errs) == 0 {
		return nil
	}

	err := r.errs[0]
	r.errs = r.errs[1:]

	return err
}

func TestLiteLLMEgressRoute(t *testing.T) {
	r := LiteLLMEgressRoute("catalog-worker-gateway.example.com", "9444")

	assert.Equal(t, workerconstants.LiteLLMEgressRouteID, r.ID)
	assert.Equal(t, workerconstants.LiteLLMPathPrefix, r.PathPrefix)
	assert.Equal(t, "catalog-worker-gateway.example.com:9444", r.DialUpstream)
	assert.Equal(t, "catalog-worker-gateway.example.com", r.ServerName)
	assert.Equal(t, "/data/worker-tls/tls.crt", r.ClientCertPath)
	assert.Equal(t, "/data/worker-tls/tls.key", r.EncryptedClientKeyPath)
	assert.Equal(t, "/data/worker-tls/ca.crt", r.TrustedCACertPath)
	assert.Equal(t, "/etc/secret/worker-mtls-encryption-secret/mtls-encryption-key", r.SecretFilePath)
}

func TestCatalogAuthEgressRoute(t *testing.T) {
	r := CatalogAuthEgressRoute("catalog-worker-gateway.example.com", "9444")

	assert.Equal(t, workerconstants.CatalogAuthEgressRouteID, r.ID)
	assert.Equal(t, workerconstants.CatalogAuthPathPrefix, r.PathPrefix)
	assert.Equal(t, "catalog-worker-gateway.example.com:9444", r.DialUpstream)
	assert.Equal(t, "catalog-worker-gateway.example.com", r.ServerName)
	assert.Equal(t, "/data/worker-tls/tls.crt", r.ClientCertPath)
}

func TestRegisterControlPlaneEgress(t *testing.T) {
	rp := &recordingProxy{}
	require.NoError(t, RegisterControlPlaneEgress(context.Background(), rp, "w1", "caddy.apps.example.com", "443"))

	require.Len(t, rp.egress, 2)
	assert.Equal(t, workerconstants.LiteLLMEgressRouteID, rp.egress[0].ID)
	assert.Equal(t, workerconstants.CatalogAuthEgressRouteID, rp.egress[1].ID)
	assert.Equal(t, "caddy.apps.example.com:443", rp.egress[1].DialUpstream)
}

func TestRegisterLiteLLMEgress(t *testing.T) {
	t.Run("success on first attempt", func(t *testing.T) {
		rp := &recordingProxy{}
		err := RegisterLiteLLMEgress(context.Background(), rp, "w1", "caddy.apps.example.com", "443")
		require.NoError(t, err)
		require.Len(t, rp.egress, 1)
		assert.Equal(t, "caddy.apps.example.com:443", rp.egress[0].DialUpstream)
	})

	t.Run("retries on error", func(t *testing.T) {
		rp := &recordingProxy{errs: []error{errors.New("temporarily down")}}
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // cancel immediately to avoid sleeping in test
		err := RegisterLiteLLMEgress(ctx, rp, "w1", "caddy.apps.example.com", "443")
		require.Error(t, err)
	})
}
