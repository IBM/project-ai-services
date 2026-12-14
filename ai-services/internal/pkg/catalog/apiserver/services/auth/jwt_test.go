package auth_test

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/auth"
)

// Two tokens of the same type issued for the same user in the same second must differ.
func TestIssuedTokensAreUnique(t *testing.T) {
	mgr := auth.NewTokenManager("test-secret-32-bytes-long-enough!", 15*time.Minute, 24*time.Hour)

	gens := map[string]func(string) (string, time.Time, error){
		"access":  mgr.GenerateAccessToken,
		"refresh": mgr.GenerateRefreshToken,
	}
	for name, gen := range gens {
		t.Run(name, func(t *testing.T) {
			seen := map[string]bool{}
			ids := map[string]bool{}
			for range 20 {
				tok, _, err := gen("user-1")
				require.NoError(t, err)
				assert.False(t, seen[tok], "token issued twice")
				seen[tok] = true

				claims := jwt.RegisteredClaims{}
				_, _, err = jwt.NewParser().ParseUnverified(tok, &claims)
				require.NoError(t, err)
				require.NotEmpty(t, claims.ID, "token must carry an ID")
				assert.False(t, ids[claims.ID], "token ID reused")
				ids[claims.ID] = true
			}
		})
	}
}
