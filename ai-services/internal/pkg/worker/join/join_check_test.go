package join

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
)

func fastVerify(t *testing.T, timeout time.Duration) {
	t.Helper()

	origTimeout, origInterval, origRequest := joinVerifyTimeout, joinVerifyInterval, joinVerifyRequestTimeout
	joinVerifyTimeout, joinVerifyInterval, joinVerifyRequestTimeout = timeout, time.Millisecond, time.Second

	t.Cleanup(func() {
		joinVerifyTimeout, joinVerifyInterval, joinVerifyRequestTimeout = origTimeout, origInterval, origRequest
	})
}

// contextWithJoinTimeout returns a context that ends after joinVerifyTimeout, as the join check does.
func contextWithJoinTimeout(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()

	return context.WithTimeout(t.Context(), joinVerifyTimeout)
}

func TestEgressHealthURL(t *testing.T) {
	t.Run("built from the Caddy host in the admin URL", func(t *testing.T) {
		t.Setenv(proxy.CaddyAdminURLEnvVar, "http://ai-services--caddy:2019")

		got, ok := egressHealthURL()

		assert.True(t, ok)
		assert.Equal(t, "http://ai-services--caddy:8080/litellm/health/liveliness", got)
	})

	t.Run("none for a worker without a Caddy", func(t *testing.T) {
		t.Setenv(proxy.CaddyAdminURLEnvVar, "")

		_, ok := egressHealthURL()

		assert.False(t, ok)
	})
}

func TestWaitForLiteLLM(t *testing.T) {
	t.Run("passes once LiteLLM answers 200", func(t *testing.T) {
		fastVerify(t, time.Second)

		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			if calls < 3 {
				w.WriteHeader(http.StatusBadGateway)

				return
			}

			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		ctx, cancel := contextWithJoinTimeout(t)
		defer cancel()

		require.NoError(t, waitForLiteLLM(ctx, srv.URL))
		assert.Equal(t, 3, calls, "it retries until the route works")
	})

	t.Run("fails with the last status when LiteLLM never answers 200", func(t *testing.T) {
		fastVerify(t, 50*time.Millisecond)

		// 421 is the Host and SNI mismatch a TLS-only check could not see.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusMisdirectedRequest)
		}))
		t.Cleanup(srv.Close)

		ctx, cancel := contextWithJoinTimeout(t)
		defer cancel()

		err := waitForLiteLLM(ctx, srv.URL)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 421")
	})

	t.Run("fails when nothing listens", func(t *testing.T) {
		fastVerify(t, 50*time.Millisecond)

		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()

		ctx, cancel := contextWithJoinTimeout(t)
		defer cancel()

		assert.Error(t, waitForLiteLLM(ctx, url))
	})
}
