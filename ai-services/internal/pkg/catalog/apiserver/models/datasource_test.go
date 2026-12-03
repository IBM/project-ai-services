package models

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceSpecificFields(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    map[string]any
		wantErr bool
	}{
		{
			name:  "excluded keys are removed",
			input: `{"id":"1","name":"n","type":"t","connection_details":{"k":"v"},"status":"s","message":"m"}`,
			want:  map[string]any{},
		},
		{
			name:  "unknown keys are kept as-is",
			input: `{"id":"1","status":"s","last_sync_at":"2026-01-01T00:00:00Z","total_files":3}`,
			want:  map[string]any{"last_sync_at": "2026-01-01T00:00:00Z", "total_files": float64(3)},
		},
		{
			name:  "nested objects are kept untouched, even with excluded key names",
			input: `{"id":"1","table":{"id":"x","name":"y"},"tags":["a","b"]}`,
			want:  map[string]any{"table": map[string]any{"id": "x", "name": "y"}, "tags": []any{"a", "b"}},
		},
		{
			name:  "empty object",
			input: `{}`,
			want:  map[string]any{},
		},
		{
			name:    "malformed JSON",
			input:   `{"id":`,
			wantErr: true,
		},
		{
			name:    "non-object JSON",
			input:   `[1,2]`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := serviceSpecificFields([]byte(tt.input))
			if tt.wantErr {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestConnectorSyncState_UnmarshalJSON(t *testing.T) {
	t.Run("typed and service-specific fields", func(t *testing.T) {
		var state ConnectorSyncState

		require.NoError(t, json.Unmarshal([]byte(`{"id":"1","status":"syncing","message":"Processing 1/2","total_files":2}`), &state))

		assert.Equal(t, "syncing", state.SyncStatus)
		assert.Equal(t, "Processing 1/2", state.Message)
		assert.Equal(t, map[string]any{"total_files": float64(2)}, state.ServiceDetails)
	})

	t.Run("malformed JSON", func(t *testing.T) {
		var state ConnectorSyncState

		require.Error(t, json.Unmarshal([]byte(`{"status":`), &state))
	})

	t.Run("wrong type for a typed field", func(t *testing.T) {
		var state ConnectorSyncState

		require.Error(t, json.Unmarshal([]byte(`{"status":5}`), &state))
	})
}

func TestConnectorItem_UnmarshalJSON(t *testing.T) {
	t.Run("id, typed and service-specific fields", func(t *testing.T) {
		var item ConnectorItem

		require.NoError(t, json.Unmarshal([]byte(`{"id":"abc","status":"ready","message":"ok","last_trained_at":"t","table":"sales"}`), &item))

		assert.Equal(t, "abc", item.ID)
		assert.Equal(t, "ready", item.SyncStatus)
		assert.Equal(t, "ok", item.Message)
		assert.Equal(t, map[string]any{"last_trained_at": "t", "table": "sales"}, item.ServiceDetails)
	})

	t.Run("decodes within a list", func(t *testing.T) {
		var page struct {
			Data []ConnectorItem `json:"data"`
		}

		require.NoError(t, json.Unmarshal([]byte(`{"data":[{"id":"a","status":"s1"},{"id":"b","status":"s2","x":1}]}`), &page))

		require.Len(t, page.Data, 2)
		assert.Equal(t, "a", page.Data[0].ID)
		assert.Equal(t, "s2", page.Data[1].SyncStatus)
		assert.Equal(t, map[string]any{"x": float64(1)}, page.Data[1].ServiceDetails)
	})

	t.Run("malformed JSON", func(t *testing.T) {
		var item ConnectorItem

		require.Error(t, json.Unmarshal([]byte(`{"id":`), &item))
	})

	t.Run("wrong type for id", func(t *testing.T) {
		var item ConnectorItem

		require.Error(t, json.Unmarshal([]byte(`{"id":5}`), &item))
	})
}

func TestConnectDatasourceRequest_OmitsEmptyServiceSettings(t *testing.T) {
	body, err := json.Marshal(ConnectDatasourceRequest{ID: "1", ConnectionDetails: map[string]any{}})
	require.NoError(t, err)
	assert.NotContains(t, string(body), "service_settings")

	body, err = json.Marshal(ConnectDatasourceRequest{ID: "1", ServiceSettings: map[string]any{"table": "t"}})
	require.NoError(t, err)
	assert.Contains(t, string(body), `"service_settings":{"table":"t"}`)
}

func TestGetApplicationDatasourceResponse_JSONShape(t *testing.T) {
	resp := GetApplicationDatasourceResponse{
		ID:       "5f1c",
		Name:     "sales-bucket",
		Status:   "connected",
		Provider: DatasourceProviderInfo{ID: "object_storage", Name: "Object Storage"},
		SyncDetails: ServiceSyncDetails{
			SyncStatus:     "up to date",
			ServiceDetails: map[string]any{"last_sync_at": "2026-12-03T10:15:00Z", "total_files": 12},
		},
	}

	body, err := json.Marshal(resp)
	require.NoError(t, err)

	assert.JSONEq(t, `{
		"id": "5f1c", "name": "sales-bucket", "status": "connected",
		"provider": {"id": "object_storage", "name": "Object Storage"},
		"sync_details": {
			"status": "up to date",
			"service_details": {"last_sync_at": "2026-12-03T10:15:00Z", "total_files": 12}
		}
	}`, string(body))
}
