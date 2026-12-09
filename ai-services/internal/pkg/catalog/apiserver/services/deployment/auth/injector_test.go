package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Only the audience is set per service; the catalog addresses live in the shared catalog-auth
// secret (see catalog_auth_secret_test.go).
func TestInjectServiceAuthValues(t *testing.T) {
	values := map[string]any{}
	InjectServiceAuthValues("digitize", values)

	assert.Equal(t, map[string]any{"authAudience": "digitize"}, values)
}

func TestInjectServiceAuthValues_PreservesExplicitAudience(t *testing.T) {
	values := map[string]any{"authAudience": "custom-aud"}
	InjectServiceAuthValues("digitize", values)

	assert.Equal(t, "custom-aud", values["authAudience"])
}

func TestInjectServiceAuthValues_NilValues(t *testing.T) {
	assert.NotPanics(t, func() { InjectServiceAuthValues("digitize", nil) })
}

// The injector is generic: the audience is the catalog ID of whichever service is deployed.
func TestInjectServiceAuthValues_DigitalAssistantServices(t *testing.T) {
	for _, svc := range []string{"chat", "similarity", "summarize", "extract", "translate", "forecast"} {
		values := map[string]any{}
		InjectServiceAuthValues(svc, values)

		assert.Equal(t, svc, values["authAudience"], svc)
	}
}
