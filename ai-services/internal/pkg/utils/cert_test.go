package utils

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadCertificatesIntoCaddy(t *testing.T) {
	var tlsCertsPatched bool
	var privateIngressRestricted bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/config/apps/tls/certificates":
			var body map[string]any
			err := json.NewDecoder(r.Body).Decode(&body)
			require.NoError(t, err)

			loadFiles, ok := body["load_files"].([]any)
			require.True(t, ok)
			require.Len(t, loadFiles, 1)

			entry, ok := loadFiles[0].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "/etc/secret/ssl/tls.crt", entry["certificate"])
			assert.Equal(t, "/etc/secret/ssl/tls.key", entry["key"])

			tlsCertsPatched = true
			w.WriteHeader(http.StatusOK)

		case "/config/apps/http/servers/private_mtls_ingress/tls_connection_policies/0/certificate_selection":
			var body map[string]any
			err := json.NewDecoder(r.Body).Decode(&body)
			require.NoError(t, err)
			anyTag, ok := body["any_tag"].([]any)
			require.True(t, ok)
			assert.Equal(t, []any{"internal_gateway"}, anyTag)

			privateIngressRestricted = true
			w.WriteHeader(http.StatusOK)

		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	err := loadCertificatesIntoCaddy("/etc/secret/ssl/tls.crt", "/etc/secret/ssl/tls.key", server.URL)
	require.NoError(t, err)
	assert.True(t, tlsCertsPatched, "expected /config/apps/tls/certificates to be updated")
	assert.True(t, privateIngressRestricted, "expected private_mtls_ingress certificate_selection to be restricted")
}

func TestGetCaddyCertificates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/config/apps/tls/certificates", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := CertResponse{
			LoadFiles: []LoadFilesEntry{
				{
					Certificate: "/etc/secret/ssl/tls.crt",
					Key:         "/etc/secret/ssl/tls.key",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	result, err := GetCaddyCertificates(context.Background(), server.URL)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, result.LoadFiles, 1)
	assert.Equal(t, "/etc/secret/ssl/tls.crt", result.LoadFiles[0].Certificate)
	assert.Equal(t, "/etc/secret/ssl/tls.key", result.LoadFiles[0].Key)
}
