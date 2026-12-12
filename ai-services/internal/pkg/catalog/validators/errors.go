package validators

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	catalogclient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
)

// newError builds an API-facing error carrying the HTTP status the handler should return.
// Anything that is not a *ValidationError is treated as an internal (500) failure.
func newError(code int, format string, args ...any) *ValidationError {
	return &ValidationError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// BadRequest returns an error that maps to HTTP 400.
func BadRequest(format string, args ...any) *ValidationError {
	return newError(http.StatusBadRequest, format, args...)
}

// NotFound returns an error that maps to HTTP 404.
func NotFound(format string, args ...any) *ValidationError {
	return newError(http.StatusNotFound, format, args...)
}

// Forbidden returns an error that maps to HTTP 403.
func Forbidden(format string, args ...any) *ValidationError {
	return newError(http.StatusForbidden, format, args...)
}

// Conflict returns an error that maps to HTTP 409.
func Conflict(format string, args ...any) *ValidationError {
	return newError(http.StatusConflict, format, args...)
}

// BadGateway returns an error that maps to HTTP 502.
func BadGateway(format string, args ...any) *ValidationError {
	return newError(http.StatusBadGateway, format, args...)
}

// Unprocessable returns an error that maps to HTTP 422.
func Unprocessable(format string, args ...any) *ValidationError {
	return newError(http.StatusUnprocessableEntity, format, args...)
}

// SanitizeLiteLLMError trims raw HTTP response bodies from LiteLLM management API errors
// (RegisterModel, DeregisterModel, DeleteKeysByAlias, etc.) into a short human-readable message.
//
// Two patterns are sanitized:
//
//  1. Go client HTTP status errors: "litellm <endpoint> returned status <N>: <body>"
//     The body can be a large JSON blob — it must never reach the DB or the API consumer.
//     These are condensed to "LiteLLM gateway error on <endpoint> (status <N>)".
//
//  2. LiteLLM Python exception prefixes: "litellm.<ClassName>: <message>"
//     Known classes are mapped to short, user-friendly strings; unknown ones have the Python
//     class prefix stripped. The "Health probe failed" prefix is never added here.
//
// All other errors — Go-side wrapper text that happens to mention "litellm" in the message
// (e.g. "failed to deregister litellm model"), pod deletion failures, panics — are returned
// verbatim so their messages are not obscured.
func SanitizeLiteLLMError(err error) string {
	if err == nil {
		return ""
	}

	raw := err.Error()

	// Pattern 1: "litellm <endpoint> returned status <N>: <body>"
	// The LiteLLM Go client uses this format exclusively for HTTP non-2xx responses. Other clients
	// (vllm, caddy, ...) use the same wording, so require the "litellm " marker before the match.
	if before, after, ok := strings.Cut(raw, " returned status "); ok && strings.Contains(before, "litellm ") {
		afterStatus := after
		statusCode := afterStatus
		if before0, _, ok := strings.Cut(afterStatus, ":"); ok {
			statusCode = strings.TrimSpace(before0)
		}
		// Extract the endpoint path, stripping any outer wrapping context ("failed to ...: litellm /path").
		prefix := before
		if lastColon := strings.LastIndex(prefix, ": "); lastColon != -1 {
			prefix = strings.TrimSpace(prefix[lastColon+2:])
		}
		prefix = strings.TrimPrefix(prefix, "litellm ")

		return fmt.Sprintf("LiteLLM gateway error on %s (status %s)", prefix, statusCode)
	}

	// Pattern 2: LiteLLM Python exception — "litellm.<ClassName>: <message>"
	if strings.Contains(raw, "litellm.") {
		msg, _ := sanitizeLiteLLMMessage(raw)

		return msg
	}

	// Not a sanitizable LiteLLM error — return verbatim.
	return raw
}

// SanitizeProbeError trims raw technical stack traces, connection internals,
// or JSON responses from a LiteLLM health probe into a short, human-readable message for the UI.
//
// Error strings are matched against the exact class name prefixes LiteLLM v1.108.26 uses in
// every exception's __str__ (e.g. "litellm.ServiceUnavailableError: ...") plus the
// network-level strings that aiohttp / httpx surface for connection failures.
func SanitizeProbeError(raw string) string {
	if raw == "" {
		return ""
	}

	msg, classified := sanitizeLiteLLMMessage(raw)
	if classified {
		return msg
	}

	return fmt.Sprintf("Health probe failed: %s", msg)
}

// sanitizeLiteLLMMessage condenses a raw LiteLLM error into a short message without any
// operation-specific prefix. The bool reports whether the error matched a known pattern;
// when false, the returned message is the cleaned raw text (Python class prefix stripped).
func sanitizeLiteLLMMessage(raw string) (string, bool) {
	raw = extractJSONEndpointError(raw)

	// LiteLLM appends "\nstack trace: ..." to the error. Drop it before classifying so line numbers
	// and file paths in the trace (e.g. "line 4015") are never mistaken for HTTP status codes.
	if tbIdx := strings.Index(raw, "\n"); tbIdx != -1 {
		raw = raw[:tbIdx]
	}

	if msg, ok := classifyProbeError(raw); ok {
		return msg, true
	}

	// Strip the "litellm.<ClassName>: " prefix so the message shown to users
	// starts with the actual error text, not the Python class path. The prefix may be
	// preceded by Go wrapping context (e.g. "failed to register: litellm.X: ...").
	if litIdx := strings.Index(raw, "litellm."); litIdx != -1 {
		if colonIdx := strings.Index(raw[litIdx:], ": "); colonIdx != -1 {
			raw = raw[litIdx+colonIdx+2:]
		}
	}

	return strings.TrimSpace(raw), false
}

// classifyProbeError maps known error patterns to short user-facing messages.
// Returns the message and true when the pattern is recognised, false otherwise.
func classifyProbeError(raw string) (string, bool) {
	switch {
	case isConnectionRefused(raw) || isServiceUnavailable(raw) || isBadGateway(raw):
		return "Service is not reachable", true
	case isTimeout(raw):
		return "Connection to model endpoint timed out", true
	case isRateLimit(raw):
		return "Model endpoint is rate limited", true
	case isAuthFailure(raw):
		return "Authentication failed: invalid API credentials", true
	case isNotFound(raw):
		return "Model not found on endpoint", true
	case isInternalServerError(raw):
		return "Model endpoint returned an internal error", true
	default:
		return "", false
	}
}

func extractJSONEndpointError(raw string) string {
	idx := strings.Index(raw, "{")
	if idx == -1 {
		return raw
	}

	var healthResp catalogclient.LiteLLMHealthResponse
	if err := json.Unmarshal([]byte(raw[idx:]), &healthResp); err == nil && len(healthResp.UnhealthyEndpoints) > 0 {
		return healthResp.UnhealthyEndpoints[0].Error
	}

	return raw
}

// isConnectionRefused matches aiohttp / httpx connection-refused strings.
func isConnectionRefused(msg string) bool {
	return strings.Contains(msg, "litellm.APIConnectionError") ||
		strings.Contains(msg, "ConnectionRefused") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "Cannot connect to host") ||
		strings.Contains(msg, "Connect call failed")
}

// isServiceUnavailable matches litellm.ServiceUnavailableError (status 503)
// and the timeout sentinel litellm returns when the health check deadline fires.
func isServiceUnavailable(msg string) bool {
	return strings.Contains(msg, "litellm.ServiceUnavailableError") ||
		strings.Contains(msg, "Service Unavailable")
}

// isBadGateway matches litellm.BadGatewayError (status 502).
func isBadGateway(msg string) bool {
	return strings.Contains(msg, "litellm.BadGatewayError") ||
		strings.Contains(msg, "Bad Gateway")
}

// isTimeout matches litellm.Timeout (status 408) and the dict sentinel
// {"error": "Timeout exceeded"} returned by run_with_timeout in health_check.py.
func isTimeout(msg string) bool {
	return strings.Contains(msg, "litellm.Timeout") ||
		strings.Contains(msg, "Timeout exceeded") ||
		strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "Client.Timeout exceeded") ||
		strings.Contains(msg, "timed out")
}

// isRateLimit matches litellm.RateLimitError (status 429).
func isRateLimit(msg string) bool {
	return strings.Contains(msg, "litellm.RateLimitError") ||
		strings.Contains(msg, "RateLimitError")
}

// isAuthFailure matches litellm.AuthenticationError (status 401).
func isAuthFailure(msg string) bool {
	return strings.Contains(msg, "litellm.AuthenticationError") ||
		strings.Contains(msg, "invalid api key") ||
		strings.Contains(msg, "Unauthorized")
}

// isNotFound matches litellm.NotFoundError (status 404).
func isNotFound(msg string) bool {
	return strings.Contains(msg, "litellm.NotFoundError")
}

// isInternalServerError matches litellm.InternalServerError (status 500).
func isInternalServerError(msg string) bool {
	return strings.Contains(msg, "litellm.InternalServerError")
}
