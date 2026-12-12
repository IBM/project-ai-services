package validators

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSanitizeLiteLLMError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "nil error",
			err:  nil,
			want: "",
		},
		{
			name: "model/delete 500 with large JSON body",
			err:  errors.New(`litellm /model/delete returned status 500: {"error":{"message":"Internal server error","traceback":"Traceback (most recent call last):\n  File..."}}`),
			want: "LiteLLM gateway error on /model/delete (status 500)",
		},
		{
			name: "key/delete 429 with body",
			err:  errors.New(`litellm /key/delete returned status 429: {"error":"rate limit exceeded for team"}`),
			want: "LiteLLM gateway error on /key/delete (status 429)",
		},
		{
			name: "model/new 400 with body",
			err:  errors.New(`litellm /model/new returned status 400: {"detail":"model already exists"}`),
			want: "LiteLLM gateway error on /model/new (status 400)",
		},
		{
			name: "wrapped error strips outer context",
			err:  errors.New(`failed to delete route from litellm: litellm /model/delete returned status 503: {"error":"service unavailable"}`),
			want: "LiteLLM gateway error on /model/delete (status 503)",
		},
		{
			name: "litellm network failure falls through to probe sanitizer",
			err:  errors.New("litellm.APIConnectionError: Cannot connect to host localhost:4000"),
			want: "Service is not reachable",
		},
		{
			name: "unclassified litellm exception has class prefix stripped without probe prefix",
			err:  errors.New("litellm.BadRequestError: model alias already in use"),
			want: "model alias already in use",
		},
		{
			name: "wrapped unclassified litellm exception has class prefix stripped",
			err:  errors.New("failed to register model: litellm.BadRequestError: model alias already in use"),
			want: "model alias already in use",
		},
		{
			name: "non-litellm client status error returned verbatim",
			err:  errors.New("vllm returned status code 401: unauthorized"),
			want: "vllm returned status code 401: unauthorized",
		},
		{
			name: "non-litellm error returned verbatim",
			err:  errors.New("failed to delete 1 pod(s)"),
			want: "failed to delete 1 pod(s)",
		},
		{
			name: "panic message returned verbatim",
			err:  errors.New("panic: boom"),
			want: "panic: boom",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, SanitizeLiteLLMError(tt.err))
		})
	}
}

func TestSanitizeProbeError(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "empty string",
			raw:  "",
			want: "",
		},
		// ── Pod not reachable (connection / 502 / 503) ───────────────────────────
		{
			name: "litellm.APIConnectionError class prefix",
			raw:  "litellm.APIConnectionError: HTTPConnectionPool(host='127.0.0.1', port=8000): Max retries exceeded",
			want: "Service is not reachable",
		},
		{
			name: "aiohttp Cannot connect to host",
			raw:  "aiohttp.ClientConnectorError: Cannot connect to host localhost:8000 ssl:default [Connect call failed ('127.0.0.1', 8000)]",
			want: "Service is not reachable",
		},
		{
			name: "generic connection refused",
			raw:  "dial tcp: connection refused",
			want: "Service is not reachable",
		},
		{
			name: "litellm.ServiceUnavailableError class prefix",
			raw:  "litellm.ServiceUnavailableError: Service Unavailable",
			want: "Service is not reachable",
		},
		{
			name: "litellm.BadGatewayError class prefix",
			raw:  "litellm.BadGatewayError: Bad Gateway",
			want: "Service is not reachable",
		},
		{
			name: "JSON unhealthy endpoint 503 is extracted and matched",
			raw:  `{"healthy_endpoints":[],"unhealthy_endpoints":[{"error":"503 Service Unavailable","model_id":"m1"}],"healthy_count":0,"unhealthy_count":1}`,
			want: "Service is not reachable",
		},
		// ── Timeout ──────────────────────────────────────────────────────────────
		{
			name: "litellm.Timeout class prefix",
			raw:  "litellm.Timeout: Request timed out",
			want: "Connection to model endpoint timed out",
		},
		{
			name: "run_with_timeout sentinel",
			raw:  "Timeout exceeded",
			want: "Connection to model endpoint timed out",
		},
		{
			name: "context deadline exceeded",
			raw:  "context deadline exceeded",
			want: "Connection to model endpoint timed out",
		},
		// ── Rate limit ───────────────────────────────────────────────────────────
		{
			name: "litellm.RateLimitError class prefix",
			raw:  "litellm.RateLimitError: LiteLLM Retried: 3 times",
			want: "Model endpoint is rate limited",
		},
		// ── Auth failure ─────────────────────────────────────────────────────────
		{
			name: "litellm.AuthenticationError class prefix",
			raw:  "litellm.AuthenticationError: invalid api key",
			want: "Authentication failed: invalid API credentials",
		},
		{
			name: "401 Unauthorized",
			raw:  "401 Unauthorized",
			want: "Authentication failed: invalid API credentials",
		},
		// ── Not found ────────────────────────────────────────────────────────────
		{
			name: "litellm.NotFoundError class prefix",
			raw:  "litellm.NotFoundError: gpt-9 is not a valid model",
			want: "Model not found on endpoint",
		},
		// ── Internal server error ────────────────────────────────────────────────
		{
			name: "litellm.InternalServerError class prefix",
			raw:  "litellm.InternalServerError: Internal server error",
			want: "Model endpoint returned an internal error",
		},
		// ── Generic / fallback ───────────────────────────────────────────────────
		{
			name: "litellm class prefix is stripped for unknown error",
			raw:  "litellm.BadRequestError: model weights not loaded",
			want: "Health probe failed: model weights not loaded",
		},
		{
			name: "litellm class prefix is stripped when wrapped with Go context",
			raw:  "failed to register model: litellm.BadRequestError: model weights not loaded",
			want: "Health probe failed: model weights not loaded",
		},
		{
			name: "multiline strips after first newline",
			raw:  "some short error\nTraceback (most recent call last):\n  ...",
			want: "Health probe failed: some short error",
		},
		{
			name: "stack trace line numbers are not status codes",
			raw:  "litellm.BadRequestError: model weights not loaded\nstack trace: Traceback (most recent call last):\n  File \"/app/litellm/main.py\", line 4015, in ahealth_check",
			want: "Health probe failed: model weights not loaded",
		},
		{
			name: "generic short message",
			raw:  "model weights not loaded",
			want: "Health probe failed: model weights not loaded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, SanitizeProbeError(tt.raw))
		})
	}
}
