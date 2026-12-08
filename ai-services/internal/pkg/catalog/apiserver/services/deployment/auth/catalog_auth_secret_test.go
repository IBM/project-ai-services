package auth

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonconstants "github.com/project-ai-services/ai-services/internal/pkg/constants"
)

func catalogAuthData(t *testing.T, isRemote bool) map[string]string {
	t.Helper()

	store := newFakeStore()
	require.NoError(t, EnsurePodmanCatalogAuthSecret(context.Background(), store, isRemote))
	require.Contains(t, store.secrets, commonconstants.CatalogAuthSecret)

	out := map[string]string{}
	for k, v := range store.secrets[commonconstants.CatalogAuthSecret] {
		out[k] = string(v)
	}

	return out
}

// A service on the catalog host reaches the catalog directly on the podman network.
func TestEnsurePodmanCatalogAuthSecret_Local(t *testing.T) {
	t.Setenv("DOMAIN_SUFFIX", "example.com")
	t.Setenv("CATALOG_PUBLIC_UI_URL", "")

	assert.Equal(t, map[string]string{
		"AUTH_JWKS_URL":             "http://ai-services--catalog:8080/.well-known/jwks.json",
		"AUTH_CATALOG_API_URL":      "http://ai-services--catalog:8080",
		"CATALOG_API_URL":           "http://ai-services--catalog:8080",
		"AUTH_JWKS_PLAINTEXT_HOSTS": "ai-services--catalog",
	}, catalogAuthData(t, false))
}

// A service on a remote Podman worker reaches the catalog through its worker's Caddy egress
// (plain HTTP in, mTLS out), so it needs no public catalog-api address and no CA bundle.
func TestEnsurePodmanCatalogAuthSecret_Remote(t *testing.T) {
	t.Setenv("DOMAIN_SUFFIX", "example.com")
	t.Setenv("CADDY_HTTPS_PORT", "8443")
	t.Setenv("CATALOG_PUBLIC_UI_URL", "")

	assert.Equal(t, map[string]string{
		"AUTH_JWKS_URL":             "http://ai-services--caddy:8080/catalog/.well-known/jwks.json",
		"AUTH_CATALOG_API_URL":      "http://ai-services--caddy:8080/catalog",
		"CATALOG_API_URL":           "http://ai-services--caddy:8080/catalog",
		"AUTH_JWKS_PLAINTEXT_HOSTS": "ai-services--caddy",
		"CATALOG_UI_URL":            "https://catalog-ui.example.com:8443",
	}, catalogAuthData(t, true))
}

func TestEnsurePodmanCatalogAuthSecret_Remote_UIURL(t *testing.T) {
	// Without a domain the UI infers the sign-in address from its own host, so the key is absent.
	t.Setenv("DOMAIN_SUFFIX", "")
	t.Setenv("CATALOG_PUBLIC_UI_URL", "")
	assert.NotContains(t, catalogAuthData(t, true), "CATALOG_UI_URL")

	// The default HTTPS port is omitted from the address.
	t.Setenv("DOMAIN_SUFFIX", "example.com")
	t.Setenv("CADDY_HTTPS_PORT", "443")
	assert.Equal(t, "https://catalog-ui.example.com", catalogAuthData(t, true)["CATALOG_UI_URL"])

	// An explicit env override wins over the derived value.
	t.Setenv("CATALOG_PUBLIC_UI_URL", "https://ui.custom.example.com")
	assert.Equal(t, "https://ui.custom.example.com", catalogAuthData(t, true)["CATALOG_UI_URL"])
}

func TestEnsurePodmanCatalogAuthSecret_StoreError(t *testing.T) {
	store := newFakeStore()
	store.createErr = errors.New("boom")

	err := EnsurePodmanCatalogAuthSecret(context.Background(), store, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "catalog auth secret")
}

const testWorkerCaddyHost = "caddy.ai-services-worker.svc.cluster.local"

func openShiftCatalogAuth(t *testing.T, workerCaddyHost string) map[string]string {
	t.Helper()

	store := newFakeStore()
	require.NoError(t, EnsureOpenShiftCatalogAuthSecret(context.Background(), store, workerCaddyHost))
	require.Contains(t, store.secrets, commonconstants.CatalogAuthSecret)

	out := map[string]string{}
	for k, v := range store.secrets[commonconstants.CatalogAuthSecret] {
		out[k] = string(v)
	}

	return out
}

// A service in the catalog's cluster reaches the catalog on its Service DNS name, and sends the
// browser to the catalog UI's public address to sign in.
func TestEnsureOpenShiftCatalogAuthSecret_CoLocated(t *testing.T) {
	t.Setenv("CATALOG_PUBLIC_UI_URL", "https://catalog-ui-ai-services.apps.cluster.example.com")

	assert.Equal(t, map[string]string{
		"AUTH_JWKS_URL":             "http://catalog-api.ai-services.svc.cluster.local:8080/.well-known/jwks.json",
		"AUTH_CATALOG_API_URL":      "http://catalog-api.ai-services.svc.cluster.local:8080",
		"CATALOG_API_URL":           "http://catalog-api.ai-services.svc.cluster.local:8080",
		"AUTH_JWKS_PLAINTEXT_HOSTS": "catalog-api.ai-services.svc.cluster.local",
		"CATALOG_UI_URL":            "https://catalog-ui-ai-services.apps.cluster.example.com",
	}, openShiftCatalogAuth(t, ""))
}

// When the catalog UI address cannot be resolved, the secret is still written, without the key, so
// the service UI keeps inferring the address from its own host name.
func TestEnsureOpenShiftCatalogAuthSecret_CoLocatedUIAddressUnknown(t *testing.T) {
	t.Setenv("CATALOG_PUBLIC_UI_URL", "")
	t.Setenv("DOMAIN_SUFFIX", "")
	// No cluster to look the Route up in.
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing"))

	data := openShiftCatalogAuth(t, "")
	assert.NotContains(t, data, "CATALOG_UI_URL")
	assert.Contains(t, data, "AUTH_JWKS_URL")
}

// A remote cluster reaches the catalog through its worker's Caddy (plain HTTP in, mTLS out), so it
// needs no public catalog-api address and no CA bundle.
func TestEnsureOpenShiftCatalogAuthSecret_Remote(t *testing.T) {
	t.Setenv("CATALOG_PUBLIC_UI_URL", "https://catalog-ui.apps.cluster.example.com")

	assert.Equal(t, map[string]string{
		"AUTH_JWKS_URL":             "http://" + testWorkerCaddyHost + ":8080/catalog/.well-known/jwks.json",
		"AUTH_CATALOG_API_URL":      "http://" + testWorkerCaddyHost + ":8080/catalog",
		"CATALOG_API_URL":           "http://" + testWorkerCaddyHost + ":8080/catalog",
		"AUTH_JWKS_PLAINTEXT_HOSTS": testWorkerCaddyHost,
		"CATALOG_UI_URL":            "https://catalog-ui.apps.cluster.example.com",
	}, openShiftCatalogAuth(t, testWorkerCaddyHost))
}

func TestWorkerCaddyHost(t *testing.T) {
	host, err := WorkerCaddyHost("w1", map[string]string{"namespace": "ai-services-worker"})
	require.NoError(t, err)
	assert.Equal(t, testWorkerCaddyHost, host)

	_, err = WorkerCaddyHost("w1", map[string]string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "re-join")
}

func TestEnsureOpenShiftCatalogAuthSecret_StoreError(t *testing.T) {
	t.Setenv("CATALOG_PUBLIC_UI_URL", "https://catalog-ui.apps.cluster.example.com")

	store := newFakeStore()
	store.createErr = errors.New("boom")

	err := EnsureOpenShiftCatalogAuthSecret(context.Background(), store, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "catalog auth secret")
}
