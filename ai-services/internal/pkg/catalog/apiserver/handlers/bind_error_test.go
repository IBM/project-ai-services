package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func bindJSON(t *testing.T, body string, req any) error {
	t.Helper()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))

	return c.ShouldBindJSON(req)
}

func bindQuery(t *testing.T, rawQuery string, req any) error {
	t.Helper()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/?"+rawQuery, nil)

	return c.ShouldBindQuery(req)
}

func TestBindErrorMessage(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "empty body",
			body: "",
			want: "Invalid request body: the body is empty",
		},
		{
			name: "malformed json",
			body: "{invalid json}",
			want: "Invalid request body: the body is not valid JSON",
		},
		{
			name: "truncated json",
			body: `{"name": "abc"`,
			want: "Invalid request body: the body is not valid JSON",
		},
		{
			name: "wrong type is named by the JSON value it takes",
			body: `{"name": 5}`,
			want: "Invalid request body: name must be text",
		},
		{
			name: "wrong type of a list",
			body: `{"name": "my-app", "catalog_id": "rag", "version": "1", "services": "x"}`,
			want: "Invalid request body: services must be a list",
		},
		{
			name: "body of the wrong shape",
			body: `[]`,
			want: "Invalid request body: the body must be an object",
		},
		{
			name: "missing fields are named by their JSON path",
			body: `{"name": "my-app", "catalog_id": "rag", "version": "1", "services": [{"catalog_id": "s", "version": "1", "components": [{}]}]}`,
			want: "Invalid request body: services[0].components[0].component_type is required",
		},
		{
			name: "name too short",
			body: `{"name": "ab", "catalog_id": "rag", "version": "1", "services": []}`,
			want: "Invalid request body: name must have at least 3 characters",
		},
		{
			name: "several failures are all reported",
			body: `{}`,
			want: "Invalid request body: name is required; catalog_id is required; version is required; services is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req models.CreateApplicationRequest
			err := bindJSON(t, tt.body, &req)
			require.Error(t, err)

			assert.Equal(t, tt.want, bindErrorMessage(err))
		})
	}
}

func TestBindErrorMessage_OneOf(t *testing.T) {
	var req models.CreateModelRequest
	err := bindJSON(t, `{"deployment_type": "cloud", "component_type": "llm", "name": "abc", "provider_id": "p", "model": "m"}`, &req)
	require.Error(t, err)

	assert.Equal(t, "Invalid request body: deployment_type must be one of: local, remote", bindErrorMessage(err))
}

func TestBindErrorMessage_SliceMin(t *testing.T) {
	var req models.ConnectDatasourcesRequest
	err := bindJSON(t, `{"datasource_ids": []}`, &req)
	require.Error(t, err)

	assert.Equal(t, "Invalid request body: datasource_ids must have at least 1 item", bindErrorMessage(err))
}

func TestBindErrorMessage_NeverLeaksInternals(t *testing.T) {
	bodies := []string{``, `{`, `[]`, `{"name": 5}`, `{}`, `{"name": "ab"}`, `{"services": [1]}`}

	// Fragments that only gin, the validator or encoding/json produce. Plain words such as "tag"
	// or "struct" are left out on purpose: a legitimate field name may contain them.
	leaks := []string{
		"Key: '", "Error:Field validation", "failed on the", // validator
		"Go struct field", "Go value of type", "cannot unmarshal", // encoding/json type errors
		"unexpected end of JSON input", "invalid character", // encoding/json syntax errors
		"models.", "CreateApplicationRequest", // Go type names
	}

	for _, body := range bodies {
		var req models.CreateApplicationRequest
		err := bindJSON(t, body, &req)
		require.Error(t, err)

		msg := bindErrorMessage(err)
		assert.NotContains(t, msg, err.Error(), "body %q echoed the raw error", body)

		for _, leak := range leaks {
			assert.NotContains(t, msg, leak, "body %q gave %q", body, msg)
		}
	}
}

// TestBindErrorDetail_KnownErrorTypes pins the mapping from error type to message with hand-built
// errors. The end-to-end tests above also depend on what gin and encoding/json return for a given
// body; if a dependency bump changes that, they fail while this test still passes, which points
// at the upstream change and not at the mapping.
func TestBindErrorDetail_KnownErrorTypes(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"empty body", io.EOF, "the body is empty"},
		{"wrapped empty body", fmt.Errorf("decode: %w", io.EOF), "the body is empty"},
		{"truncated body", io.ErrUnexpectedEOF, "the body is not valid JSON"},
		{"syntax error", &json.SyntaxError{}, "the body is not valid JSON"},
		{"too large", &http.MaxBytesError{Limit: 10}, "the body is too large"},
		{
			"whole body is a list, not an object",
			&json.UnmarshalTypeError{Value: "array", Type: reflect.TypeOf(struct{}{})},
			"the body must be an object",
		},
		{
			"whole body is a list, target is a map",
			&json.UnmarshalTypeError{Value: "array", Type: reflect.TypeOf(map[string]any{})},
			"the body must be an object",
		},
		{
			"text field given a number",
			&json.UnmarshalTypeError{Value: "number", Type: reflect.TypeOf(""), Field: "name"},
			"name must be text",
		},
		{
			"list field given text",
			&json.UnmarshalTypeError{Value: "string", Type: reflect.TypeOf([]string{}), Field: "services"},
			"services must be a list",
		},
		{"unknown error", errors.New("anything else"), ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, bindErrorDetail("the body", tt.err))
		})
	}
}

func TestBindErrorMessage_UnknownErrorFallsBackToPrefix(t *testing.T) {
	assert.Equal(t, "Invalid request body", bindErrorMessage(errors.New("something unexpected: secret detail")))
}

func TestBindErrorMessage_BodyTooLarge(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name": "`+strings.Repeat("a", 100)+`"}`))
	c.Request.Body = http.MaxBytesReader(w, c.Request.Body, 10)

	var req models.CreateApplicationRequest
	err := c.ShouldBindJSON(&req)
	require.Error(t, err)

	assert.Equal(t, "Invalid request body: the body is too large", bindErrorMessage(err))
}

type validatedQuery struct {
	Page   int    `form:"page" binding:"min=1"`
	Status string `form:"status" binding:"required,oneof=up down"`
	Email  string `form:"email" binding:"omitempty,email"`
	ID     string `form:"id" binding:"omitempty,uuid"`
	Flag   bool   `form:"flag"`
}

func TestQueryErrorMessage(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  string
	}{
		{
			name:  "fields are named by their query parameter",
			query: "page=1",
			want:  "Invalid query parameters: status is required",
		},
		{
			name:  "number below minimum compares by value",
			query: "page=0&status=up",
			want:  "Invalid query parameters: page must be at least 1",
		},
		{
			name:  "oneof",
			query: "page=1&status=sideways",
			want:  "Invalid query parameters: status must be one of: up, down",
		},
		{
			name:  "email",
			query: "page=1&status=up&email=nope",
			want:  "Invalid query parameters: email must be a valid email address",
		},
		{
			name:  "uuid",
			query: "page=1&status=up&id=nope",
			want:  "Invalid query parameters: id must be a valid UUID",
		},
		{
			name:  "unparseable number quotes the value",
			query: "page=abc&status=up",
			want:  `Invalid query parameters: "abc" is not a whole number`,
		},
		{
			name:  "unparseable bool quotes the value",
			query: "page=1&status=up&flag=maybe",
			want:  `Invalid query parameters: "maybe" is not true or false`,
		},
		{
			name:  "number out of range",
			query: "page=99999999999999999999&status=up",
			want:  `Invalid query parameters: "99999999999999999999" is out of range`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req validatedQuery
			err := bindQuery(t, tt.query, &req)
			require.Error(t, err)

			assert.Equal(t, tt.want, queryErrorMessage(err))
		})
	}
}

func TestQueryErrorMessage_DatasourceData(t *testing.T) {
	var req models.DatasourceDataRequest
	err := bindQuery(t, "type=tables&unexpected=1", &req)
	require.NoError(t, err)
}

func TestNumberErrorMessage_TruncatesLongValue(t *testing.T) {
	long := strings.Repeat("x", 500)
	_, err := strconv.ParseInt(long, 10, 64)

	var numErr *strconv.NumError
	require.ErrorAs(t, err, &numErr)

	want := `"` + strings.Repeat("x", maxQuotedValueRunes) + `..." is not a whole number`
	assert.Equal(t, want, numberErrorMessage(numErr))
}

func TestNumberErrorMessage(t *testing.T) {
	_, err := strconv.ParseFloat("x", 64)

	var numErr *strconv.NumError
	require.ErrorAs(t, err, &numErr)

	assert.Equal(t, `"x" is not a valid number`, numberErrorMessage(numErr))
}

type limitsBody struct {
	Count  int            `json:"count" binding:"gte=2,lte=5"`
	Tags   []string       `json:"tags" binding:"max=1"`
	Labels map[string]int `json:"labels" binding:"len=1"`
	Code   string         `json:"code" binding:"len=3"`
	Items  []string       `json:"items" binding:"unique"`
	Prefix string         `json:"prefix" binding:"startswith=ai-"`
	Level  int            `json:"level" binding:"gt=0,lt=3"`
}

func TestBindErrorMessage_Limits(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"gte on a number", `{"count": 1, "labels": {"a": 1}, "code": "abc", "prefix": "ai-", "level": 1}`, "count must be at least 2"},
		{"lte on a number", `{"count": 9, "labels": {"a": 1}, "code": "abc", "prefix": "ai-", "level": 1}`, "count must be at most 5"},
		{"max on a list", `{"count": 2, "tags": ["a", "b"], "labels": {"a": 1}, "code": "abc", "prefix": "ai-", "level": 1}`, "tags must have at most 1 item"},
		{"len on a map", `{"count": 2, "labels": {"a": 1, "b": 2}, "code": "abc", "prefix": "ai-", "level": 1}`, "labels must have exactly 1 item"},
		{"len on a string", `{"count": 2, "labels": {"a": 1}, "code": "ab", "prefix": "ai-", "level": 1}`, "code must have exactly 3 characters"},
		{"unique", `{"count": 2, "labels": {"a": 1}, "code": "abc", "items": ["a", "a"], "prefix": "ai-", "level": 1}`, "items must not contain duplicate values"},
		{"startswith", `{"count": 2, "labels": {"a": 1}, "code": "abc", "prefix": "x", "level": 1}`, `prefix must start with "ai-"`},
		{"gt on a number", `{"count": 2, "labels": {"a": 1}, "code": "abc", "prefix": "ai-", "level": 0}`, "level must be greater than 0"},
		{"lt on a number", `{"count": 2, "labels": {"a": 1}, "code": "abc", "prefix": "ai-", "level": 3}`, "level must be less than 3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req limitsBody
			err := bindJSON(t, tt.body, &req)
			require.Error(t, err)

			assert.Equal(t, "Invalid request body: "+tt.want, bindErrorMessage(err))
		})
	}
}

type unknownRuleBody struct {
	Value string `json:"value" binding:"excludesall=!"`
}

func TestBindErrorMessage_UnlistedRuleReadsAsInvalid(t *testing.T) {
	var req unknownRuleBody
	err := bindJSON(t, `{"value": "a!"}`, &req)
	require.Error(t, err)

	assert.Equal(t, "Invalid request body: value is invalid", bindErrorMessage(err))
}
