package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/middleware"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testDatasourceUserID = "user-123"

// mockDatasourceDataService embeds mockDatasourceServiceForAuth and records GetDatasourceData calls.
type mockDatasourceDataService struct {
	mockDatasourceServiceForAuth

	called bool
	lastID uuid.UUID
	lastRq models.DatasourceDataRequest
	resp   *models.DatasourceDataResponse
	err    error
}

func (m *mockDatasourceDataService) GetDatasourceData(_ context.Context, id uuid.UUID, req models.DatasourceDataRequest) (*models.DatasourceDataResponse, error) {
	m.called = true
	m.lastID = id
	m.lastRq = req

	return m.resp, m.err
}

// newDatasourceDataRouter registers GetDatasourceData; a non-empty userID is injected as the authenticated user.
func newDatasourceDataRouter(svc *mockDatasourceDataService, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/datasources/:id/data", func(c *gin.Context) {
		if userID != "" {
			c.Set(middleware.CtxUserIDKey, userID)
		}
		c.Next()
	}, NewDatasourceHandler(svc).GetDatasourceData)

	return r
}

func doDatasourceDataRequest(r *gin.Engine, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

	return rec
}

func TestGetDatasourceData_InvalidID(t *testing.T) {
	svc := &mockDatasourceDataService{}

	rec := doDatasourceDataRequest(newDatasourceDataRouter(svc, testDatasourceUserID), "/datasources/not-a-uuid/data?type=tables")

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.False(t, svc.called)
}

func TestGetDatasourceData_Unauthorized(t *testing.T) {
	svc := &mockDatasourceDataService{}

	rec := doDatasourceDataRequest(newDatasourceDataRouter(svc, ""), "/datasources/"+uuid.NewString()+"/data?type=tables")

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.False(t, svc.called)
}

func TestGetDatasourceData_Success_PassesTypedRequestAndUser(t *testing.T) {
	id := uuid.New()
	svc := &mockDatasourceDataService{
		resp: &models.DatasourceDataResponse{
			DatasourceID: id,
			Provider:     "db2_for_i",
			Type:         "columns",
			Data:         []string{"ID", "NAME"},
		},
	}

	rec := doDatasourceDataRequest(newDatasourceDataRouter(svc, testDatasourceUserID),
		"/datasources/"+id.String()+"/data?type=columns&table=ORDERS&extra=ignored")

	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, svc.called)
	assert.Equal(t, id, svc.lastID)
	assert.Equal(t, models.DatasourceDataRequest{Type: "columns", Table: "ORDERS", CreatedBy: testDatasourceUserID}, svc.lastRq)

	var got models.DatasourceDataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, id, got.DatasourceID)
	assert.Equal(t, "columns", got.Type)
}

func TestGetDatasourceData_CreatedByCannotBeSetFromQuery(t *testing.T) {
	svc := &mockDatasourceDataService{resp: &models.DatasourceDataResponse{}}

	rec := doDatasourceDataRequest(newDatasourceDataRouter(svc, testDatasourceUserID),
		"/datasources/"+uuid.NewString()+"/data?type=tables&CreatedBy=attacker&created_by=attacker")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, testDatasourceUserID, svc.lastRq.CreatedBy)
}

func TestGetDatasourceData_ServiceErrors(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode int
		wantBody string
	}{
		{"not found", validators.NotFound("datasource not found"), http.StatusNotFound, "datasource not found"},
		{"forbidden", validators.Forbidden("user does not own this datasource"), http.StatusForbidden, "user does not own this datasource"},
		{"bad request", &validators.ValidationError{Code: http.StatusBadRequest, Message: "bad type"}, http.StatusBadRequest, "bad type"},
		{"gateway timeout", &validators.ValidationError{Code: http.StatusGatewayTimeout, Message: "timed out"}, http.StatusGatewayTimeout, "timed out"},
		{"unexpected error hides details", errors.New("secret internal detail"), http.StatusInternalServerError, "Failed to get datasource data"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockDatasourceDataService{err: tt.err}

			rec := doDatasourceDataRequest(newDatasourceDataRouter(svc, testDatasourceUserID),
				"/datasources/"+uuid.NewString()+"/data?type=tables")

			assert.Equal(t, tt.wantCode, rec.Code)

			var body ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tt.wantBody, body.Error)
		})
	}
}
