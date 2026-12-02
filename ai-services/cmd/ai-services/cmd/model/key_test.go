package model

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogConfig "github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

func TestKeyGenerateCmd_RequiresModelFlag(t *testing.T) {
	cmd := newKeyGenerateCmd()
	cmd.SetArgs([]string{})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true

	err := cmd.Execute()

	assert.Error(t, err)
	assert.Contains(t, err.Error(), `required flag(s) "model" not set`)
}

func TestModelCmd_HasKeyGenerate(t *testing.T) {
	cmd, _, err := ModelCmd().Find([]string{"key", "generate"})

	assert.NoError(t, err)
	assert.Equal(t, "generate", cmd.Name())
	assert.NotNil(t, cmd.Flags().Lookup(modelFlag))
}

// setupKeyServer starts a fake catalog server that lists a single model named "my-model" (ID
// "m1") and answers the key generation request with keyStatus and keyBody. Credentials are
// written to a temp config dir so runKeyGenerate needs no login.
func setupKeyServer(t *testing.T, keyStatus int, keyBody string) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/keys") {
			w.WriteHeader(keyStatus)
			_, _ = w.Write([]byte(keyBody))

			return
		}

		_ = json.NewEncoder(w).Encode(struct {
			Data       []catalogClient.Model    `json:"data"`
			Pagination types.PaginationMetadata `json:"pagination"`
		}{
			Data:       []catalogClient.Model{{ID: "m1", Name: "my-model"}},
			Pagination: types.PaginationMetadata{Page: 1},
		})
	}))
	t.Cleanup(srv.Close)

	// os.UserConfigDir() honours HOME on macOS and XDG_CONFIG_HOME on Linux.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	require.NoError(t, catalogConfig.Save(catalogConfig.Credentials{
		ServerURL:         srv.URL,
		AccessToken:       "token",
		RefreshToken:      "refresh",
		AccessTokenExpiry: time.Now().Add(time.Hour),
	}))
}

func TestRunKeyGenerate(t *testing.T) {
	tests := []struct {
		name      string
		modelName string
		status    int
		body      string
		wantOut   string
		wantErr   string
	}{
		{
			name:      "success prints only the key",
			modelName: "my-model",
			status:    http.StatusOK,
			body:      `{"key":"sk-abc123","type":"public","model":"my-model"}`,
			wantOut:   "sk-abc123\n",
		},
		{
			name:      "empty key is an error",
			modelName: "my-model",
			status:    http.StatusOK,
			body:      `{"key":"","type":"public","model":"my-model"}`,
			wantErr:   "server returned an empty key",
		},
		{
			name:      "missing key is an error",
			modelName: "my-model",
			status:    http.StatusOK,
			body:      `{}`,
			wantErr:   "server returned an empty key",
		},
		{
			name:      "server error",
			modelName: "my-model",
			status:    http.StatusInternalServerError,
			body:      `{"error":"boom"}`,
			wantErr:   "failed to generate key",
		},
		{
			name:      "unknown model",
			modelName: "other-model",
			status:    http.StatusOK,
			body:      `{"key":"sk-abc123"}`,
			wantErr:   "not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupKeyServer(t, tt.status, tt.body)

			var out bytes.Buffer

			err := runKeyGenerate(context.Background(), &out, tt.modelName)

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Empty(t, out.String(), "stdout must stay empty on error")

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantOut, out.String())
		})
	}
}
