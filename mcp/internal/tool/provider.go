package tool

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/project-ai-services/mcp/internal/authenticator"
	"github.com/project-ai-services/mcp/internal/types"
)
// magicBytesLen is the number of leading bytes required to identify a file type by its magic bytes signature.
const magicBytesLen = 4

// requestIDHeader is the (lowercased) header carrying the request ID to the downstream service.
const requestIDHeader = "x-request-id"


// Provider provides a single tool based on an OpenAPI operation
type Provider struct {
	operation     types.OperationInfo
	endpoint      string
	authenticator authenticator.Authenticator
	globalQuery   map[string]string
	globalHeaders map[string]string
	bodyName      string
	inputSchema   *jsonschema.Schema
	tlsSkipVerify bool
}

// NewProvider creates a new tool provider
func NewProvider(operation types.OperationInfo, endpoint string,
	auth authenticator.Authenticator,
	globalQuery, globalHeaders map[string]string,
	tlsSkipVerify bool) (*Provider, error) {
	provider := &Provider{
		operation:     operation,
		endpoint:      endpoint,
		authenticator: auth,
		globalQuery:   globalQuery,
		globalHeaders: globalHeaders,
		bodyName:      getBodyName(operation),
		tlsSkipVerify: tlsSkipVerify,
	}

	provider.inputSchema = provider.buildInputSchema()

	return provider, nil
}

// getBodyName determines the appropriate name for the request body parameter
func getBodyName(operation types.OperationInfo) string {
	if strings.HasPrefix(operation.OperationID, "create_") || strings.HasPrefix(operation.OperationID, "replace_") {
		return "prototype"
	} else if operation.Method == types.PATCH {
		return "patch"
	}

	return "data"
}

// isText reports whether data is non-empty, valid UTF-8 text with no null bytes.
func isText(data []byte) bool {
	return len(data) > 0 && utf8.Valid(data) && !bytes.Contains(data, []byte{0})
}

// detectFilename returns a filename with the correct extension based on file magic bytes.
// Text content (including Markdown, which cannot be told apart from plain text) is named ".txt".
// Falls back to "<fieldname>-<index>.bin" if the type is unrecognised.
func detectFilename(data []byte, fieldName string, index int) string {
	if len(data) >= magicBytesLen {
		// PDF: %PDF
		if data[0] == 0x25 && data[1] == 0x50 && data[2] == 0x44 && data[3] == 0x46 {
			return fmt.Sprintf("%s-%d.pdf", fieldName, index)
		}
		// DOCX / ZIP-based: PK\x03\x04
		if data[0] == 0x50 && data[1] == 0x4B && data[2] == 0x03 && data[3] == 0x04 {
			return fmt.Sprintf("%s-%d.docx", fieldName, index)
		}
	}

	if isText(data) {
		return fmt.Sprintf("%s-%d.txt", fieldName, index)
	}

	return fmt.Sprintf("%s-%d.bin", fieldName, index)
}

// detectMIMEType returns the MIME type based on file magic bytes.
func detectMIMEType(data []byte) string {
	if len(data) >= magicBytesLen {
		if data[0] == 0x25 && data[1] == 0x50 && data[2] == 0x44 && data[3] == 0x46 {
			return "application/pdf"
		}
		if data[0] == 0x50 && data[1] == 0x4B && data[2] == 0x03 && data[3] == 0x04 {
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		}
	}

	if isText(data) {
		return "text/plain"
	}

	return "application/octet-stream"
}



// schemaBuilder helps build JSON schemas incrementally
type schemaBuilder struct {
	properties map[string]*jsonschema.Schema
	required   []string
}

// toSchema converts the builder to a final schema
func (sb *schemaBuilder) toSchema() *jsonschema.Schema {
	schema := &jsonschema.Schema{
		Type:       "object",
		Properties: sb.properties,
	}
	if len(sb.required) > 0 {
		schema.Required = sb.required
	}

	return schema
}

// addProperty adds a property to the schema
func (sb *schemaBuilder) addProperty(name string, prop *jsonschema.Schema, required bool) {
	if prop != nil {
		sb.properties[name] = prop
		if required {
			sb.required = append(sb.required, name)
		}
	}
}

// GetTool returns the MCP tool definition
func (p *Provider) GetTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        p.operation.OperationID,
		Description: p.operation.Description,
		InputSchema: p.inputSchema,
	}
}

// buildInputSchema builds the JSON schema for the tool's input
func (p *Provider) buildInputSchema() *jsonschema.Schema {
	sb := &schemaBuilder{
		properties: make(map[string]*jsonschema.Schema),
		required:   []string{},
	}

	p.addPathParametersToSchema(sb)
	p.addQueryParametersToSchema(sb)
	p.addHeaderParametersToSchema(sb)
	p.addRequestBodyToSchema(sb)

	return sb.toSchema()
}

// addPathParametersToSchema adds path parameters to the schema
func (p *Provider) addPathParametersToSchema(sb *schemaBuilder) {
	for _, param := range p.operation.Parameters {
		if param.In == "path" {
			paramSchema := p.buildParameterSchema(param)
			sb.addProperty(param.Name, paramSchema, param.Required)
		}
	}
}

// addQueryParametersToSchema adds query parameters to the schema
func (p *Provider) addQueryParametersToSchema(sb *schemaBuilder) {
	queryParams := p.getQueryParameters()
	if len(queryParams) > 0 {
		querySchema := p.buildQuerySchema(queryParams)
		if querySchema != nil {
			required := hasRequiredFields(querySchema)
			sb.addProperty("query", querySchema, required)
		}
	}
}

// addHeaderParametersToSchema adds header parameters to the schema
func (p *Provider) addHeaderParametersToSchema(sb *schemaBuilder) {
	headerParams := p.getHeaderParameters()
	if len(headerParams) > 0 {
		headerSchema := p.buildHeaderSchema(headerParams)
		if headerSchema != nil {
			required := hasRequiredFields(headerSchema)
			sb.addProperty("headers", headerSchema, required)
		}
	}
}

// addRequestBodyToSchema adds request body to the schema
func (p *Provider) addRequestBodyToSchema(sb *schemaBuilder) {
	if p.operation.RequestBody != nil {
		bodySchema := p.buildRequestBodySchema()
		sb.addProperty(p.bodyName, bodySchema, p.operation.RequestBody.Required)
	}
}

// getQueryParameters returns non-global query parameters
func (p *Provider) getQueryParameters() []types.ParameterInfo {
	var params []types.ParameterInfo
	for _, param := range p.operation.Parameters {
		if param.In == "query" {
			// Check if it's a global parameter
			if _, isGlobal := p.globalQuery[param.Name]; !isGlobal {
				params = append(params, param)
			}
		}
	}

	return params
}

// getHeaderParameters returns non-global, non-auth header parameters
func (p *Provider) getHeaderParameters() []types.ParameterInfo {
	var params []types.ParameterInfo
	for _, param := range p.operation.Parameters {
		if param.In == "header" && strings.ToLower(param.Name) != "authorization" {
			// Check if it's a global parameter
			if _, isGlobal := p.globalHeaders[strings.ToLower(param.Name)]; !isGlobal {
				params = append(params, param)
			}
		}
	}

	return params
}

// buildParameterSchema builds a schema for a parameter
func (p *Provider) buildParameterSchema(param types.ParameterInfo) *jsonschema.Schema {
	if param.Schema == nil {
		return &jsonschema.Schema{
			Description: param.Description,
		}
	}

	// Clone the schema and add description if needed
	schema := param.Schema
	if param.Description != "" && schema.Description == "" {
		// Create a shallow copy to avoid modifying the original
		copy := *schema
		copy.Description = param.Description
		schema = &copy
	}

	return schema
}

// buildQuerySchema builds a schema for query parameters
func (p *Provider) buildQuerySchema(params []types.ParameterInfo) *jsonschema.Schema {
	if len(params) == 0 {
		return nil
	}

	schema := &jsonschema.Schema{
		Type:       "object",
		Properties: make(map[string]*jsonschema.Schema),
	}

	var required []string

	for _, param := range params {
		schema.Properties[param.Name] = p.buildParameterSchema(param)
		if param.Required {
			required = append(required, param.Name)
		}
	}

	if len(required) > 0 {
		schema.Required = required
	}

	return schema
}

// buildHeaderSchema builds a schema for header parameters
func (p *Provider) buildHeaderSchema(params []types.ParameterInfo) *jsonschema.Schema {
	if len(params) == 0 {
		return nil
	}

	schema := &jsonschema.Schema{
		Type:       "object",
		Properties: make(map[string]*jsonschema.Schema),
	}

	var required []string

	for _, param := range params {
		// Use lowercase header names
		headerName := strings.ToLower(param.Name)
		schema.Properties[headerName] = p.buildParameterSchema(param)
		if param.Required {
			required = append(required, headerName)
		}
	}

	if len(required) > 0 {
		schema.Required = required
	}

	return schema
}

// buildRequestBodySchema builds a schema for the request body
func (p *Provider) buildRequestBodySchema() *jsonschema.Schema {
	if p.operation.RequestBody == nil || p.operation.RequestBody.Schema == nil {
		return nil
	}

	return p.operation.RequestBody.Schema
}

// Execute executes the tool operation
func (p *Provider) Execute(ctx context.Context, params *mcp.CallToolParamsRaw) (*mcp.CallToolResult, error) {
	// Build the request URL
	requestURL, err := p.buildRequestURL(params)
	if err != nil {
		return nil, err
	}

	// Build headers
	headers, err := p.buildHeaders(ctx, params)
	if err != nil {
		return nil, err
	}

	// Build request body
	var body io.Reader
	if p.operation.RequestBody != nil {
		var args map[string]interface{}
		if len(params.Arguments) > 0 {
			if err := json.Unmarshal(params.Arguments, &args); err != nil {
				return nil, fmt.Errorf("failed to unmarshal arguments: %w", err)
			}
		} else {
			args = make(map[string]interface{})
		}

		if bodyData, exists := args[p.bodyName]; exists {
			if strings.Contains(strings.ToLower(p.operation.RequestBody.ContentType), "multipart/form-data") {
				var buf bytes.Buffer
				w := multipart.NewWriter(&buf)
				if fields, ok := bodyData.(map[string]interface{}); ok {
					for k, v := range fields {
						// Handle arrays (e.g. files: [base64str, ...])
						var values []interface{}
						if arr, ok := v.([]interface{}); ok {
							values = arr
						} else {
							values = []interface{}{v}
						}
						for i, item := range values {
							str := fmt.Sprintf("%v", item)
							// Try to decode as base64 binary — if successful treat as file part
							if decoded, err := base64.StdEncoding.DecodeString(str); err == nil {
								filename := detectFilename(decoded, k, i)
								mimeType := detectMIMEType(decoded)
								h := make(textproto.MIMEHeader)
								h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, k, filename))
								h.Set("Content-Type", mimeType)
								fw, err := w.CreatePart(h)
								if err != nil {
									return nil, fmt.Errorf("failed to create file part %q: %w", k, err)
								}
								if _, err := fw.Write(decoded); err != nil {
									return nil, fmt.Errorf("failed to write file part %q: %w", k, err)
								}
							} else {
								fw, err := w.CreateFormField(k)
								if err != nil {
									return nil, fmt.Errorf("failed to create form field %q: %w", k, err)
								}
								if _, err := fmt.Fprintf(fw, "%s", str); err != nil {
									return nil, fmt.Errorf("failed to write form field %q: %w", k, err)
								}
							}
						}
					}
				}
				if err := w.Close(); err != nil {
					return nil, fmt.Errorf("failed to close multipart writer: %w", err)
				}
				body = &buf
				headers["content-type"] = w.FormDataContentType()
			} else {
				bodyBytes, err := json.Marshal(bodyData)
				if err != nil {
					return nil, fmt.Errorf("failed to marshal request body: %w", err)
				}
				body = bytes.NewReader(bodyBytes)
				headers["content-type"] = p.operation.RequestBody.ContentType
			}
		}
	}

	// Create HTTP request
	httpRequest, err := http.NewRequestWithContext(ctx, string(p.operation.Method), requestURL, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}

	// Set headers
	for k, v := range headers {
		httpRequest.Header.Set(k, v)
	}

	// Execute request
	client := &http.Client{}
	if p.tlsSkipVerify {
		// #nosec G402 - verification is skipped only when the user passes --tls-skip-verify
		client.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}
	}
	response, err := client.Do(httpRequest)
	if err != nil {
		return nil, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("failed to close response body: %v", err)
		}
	}()

	// Read response
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	textContent := &mcp.TextContent{
		Text: string(responseBody),
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{textContent},
	}, nil
}

// buildRequestURL builds the complete request URL
func (p *Provider) buildRequestURL(params *mcp.CallToolParamsRaw) (string, error) {
	var args map[string]interface{}
	if len(params.Arguments) > 0 {
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			return "", fmt.Errorf("failed to unmarshal arguments: %w", err)
		}
	} else {
		args = make(map[string]interface{})
	}

	// Determine base URL
	baseURL := p.endpoint

	// Replace path parameters
	path := p.operation.Path
	pathParamRegex := regexp.MustCompile(`\{([^}]+)\}`)
	path = pathParamRegex.ReplaceAllStringFunc(path, func(match string) string {
		paramName := match[1 : len(match)-1] // Remove { and }
		if value, exists := args[paramName]; exists {
			return fmt.Sprintf("%v", value)
		}

		return match
	})

	// Build query parameters
	queryParams := url.Values{}

	// Add global query parameters
	for k, v := range p.globalQuery {
		queryParams.Set(k, v)
	}

	// Add default limit for operations that support it
	if p.hasLimitParameter() {
		if _, exists := queryParams["limit"]; !exists {
			queryParams.Set("limit", "10")
		}
	}

	// Add request-specific query parameters
	if queryArgs, exists := args["query"]; exists {
		if queryMap, ok := queryArgs.(map[string]interface{}); ok {
			for k, v := range queryMap {
				queryParams.Set(k, fmt.Sprintf("%v", v))
			}
		}
	}

	// Construct final URL
	fullURL := baseURL + path
	if len(queryParams) > 0 {
		fullURL += "?" + queryParams.Encode()
	}

	return fullURL, nil
}

// buildHeaders builds the request headers
func (p *Provider) buildHeaders(ctx context.Context, params *mcp.CallToolParamsRaw) (map[string]string, error) {
	headers := make(map[string]string)

	// Add global headers
	for k, v := range p.globalHeaders {
		headers[k] = v
	}

	// Add request-specific headers
	var args map[string]interface{}
	if len(params.Arguments) > 0 {
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			return nil, fmt.Errorf("failed to unmarshal arguments: %w", err)
		}
	} else {
		args = make(map[string]interface{})
	}

	if headerArgs, exists := args["headers"]; exists {
		if headerMap, ok := headerArgs.(map[string]interface{}); ok {
			for k, v := range headerMap {
				headers[strings.ToLower(k)] = fmt.Sprintf("%v", v)
			}
		}
	}

	// Add request ID: reuse the caller's X-Request-ID, otherwise this is the initial
	// caller, so create one. The downstream service picks it up instead of generating its own.
	if _, exists := headers[requestIDHeader]; !exists {
		requestID := ""
		if httpHeaders, ok := ctx.Value(types.RequestHeadersKey).(http.Header); ok {
			requestID = strings.TrimSpace(httpHeaders.Get(requestIDHeader))
		}
		if requestID == "" {
			requestID = uuid.New().String()
		}
		headers[requestIDHeader] = requestID
	}

	// Add authorization header
	if p.authenticator.IsPassthrough() {
		// For passthrough auth, look for authorization header in request context
		if requestHeaders := ctx.Value(types.RequestHeadersKey); requestHeaders != nil {
			if httpHeaders, ok := requestHeaders.(http.Header); ok {
				auth := httpHeaders.Get("Authorization")
				if auth == "" {
					return nil, fmt.Errorf("Authorization header is required when using passthrough authentication mode. The client must provide the 'Authorization' header in the HTTP request")
				}
				headers["authorization"] = auth
			} else {
				return nil, fmt.Errorf("Authorization header is required when using passthrough authentication mode")
			}
		} else {
			return nil, fmt.Errorf("Authorization header is required when using passthrough authentication mode")
		}
	} else {
		token, err := p.authenticator.GetBearerToken(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get bearer token: %w", err)
		}
		headers["authorization"] = fmt.Sprintf("Bearer %s", token)
	}

	return headers, nil
}

// hasLimitParameter checks if the operation has a limit parameter
func (p *Provider) hasLimitParameter() bool {
	for _, param := range p.operation.Parameters {
		if param.In == "query" && param.Name == "limit" {
			return true
		}
	}

	return false
}

// hasRequiredFields checks if a schema has required fields
func hasRequiredFields(schema *jsonschema.Schema) bool {
	return schema != nil && len(schema.Required) > 0
}
