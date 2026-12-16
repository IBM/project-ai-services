package auth_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/auth"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/miq"
)

// memBlacklist is an in-memory TokenBlacklist. AddIfAbsent is atomic, like the database insert.
type memBlacklist struct {
	mu      sync.Mutex
	entries map[string]bool
	addErr  error // returned by AddIfAbsent when set
}

func newMemBlacklist() *memBlacklist { return &memBlacklist{entries: map[string]bool{}} }

func key(token, tokenType string) string { return tokenType + ":" + token }

func (b *memBlacklist) Add(_ context.Context, token, tokenType string, _ time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entries[key(token, tokenType)] = true
}

func (b *memBlacklist) AddIfAbsent(_ context.Context, token, tokenType string, _ time.Time) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.addErr != nil {
		return false, b.addErr
	}
	k := key(token, tokenType)
	if b.entries[k] {
		return false, nil
	}
	b.entries[k] = true

	return true, nil
}

func (b *memBlacklist) Contains(_ context.Context, token, tokenType string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.entries[key(token, tokenType)]
}

func (b *memBlacklist) Stop() {}

func newRefreshService(t *testing.T, bl repository.TokenBlacklist) auth.Service {
	t.Helper()
	tokenMgr := auth.NewTokenManager("test-secret-32-bytes-long-enough!", 15*time.Minute, 24*time.Hour)
	stub := &stubMIQClient{info: &miq.UserInfo{ExternalID: "42", UserName: "operator1", FullName: "Op"}}

	return auth.NewAuthServiceWithMIQ(repository.NewInMemoryUserRepo(), tokenMgr, bl, stub)
}

func TestRefresh_RejectsLoggedOutToken(t *testing.T) {
	ctx := context.Background()
	svc := newRefreshService(t, newMemBlacklist())

	access, refresh, err := svc.LoginWithToken(ctx, "tok")
	require.NoError(t, err)
	require.NoError(t, svc.Logout(ctx, access, refresh))

	_, _, err = svc.RefreshTokens(ctx, refresh)
	assert.ErrorIs(t, err, auth.ErrInvalidRefreshToken)
}

func TestRefresh_RejectsAlreadyUsedToken(t *testing.T) {
	ctx := context.Background()
	svc := newRefreshService(t, newMemBlacklist())

	_, refresh, err := svc.LoginWithToken(ctx, "tok")
	require.NoError(t, err)

	access2, refresh2, err := svc.RefreshTokens(ctx, refresh)
	require.NoError(t, err)
	assert.NotEmpty(t, access2)
	assert.NotEqual(t, refresh, refresh2, "refresh must return a new refresh token")

	_, _, err = svc.RefreshTokens(ctx, refresh)
	assert.ErrorIs(t, err, auth.ErrInvalidRefreshToken)

	// The new refresh token is not affected by retiring the old one.
	access3, refresh3, err := svc.RefreshTokens(ctx, refresh2)
	require.NoError(t, err)
	assert.NotEmpty(t, access3)
	assert.NotEmpty(t, refresh3)
}

func TestRefresh_NormalFlow(t *testing.T) {
	ctx := context.Background()
	svc := newRefreshService(t, newMemBlacklist())

	access, refresh, err := svc.LoginWithToken(ctx, "tok")
	require.NoError(t, err)

	access2, refresh2, err := svc.RefreshTokens(ctx, refresh)
	require.NoError(t, err)
	require.NoError(t, svc.Logout(ctx, access2, refresh2))
	assert.NotEqual(t, access, access2)

	_, _, err = svc.RefreshTokens(ctx, refresh2)
	assert.ErrorIs(t, err, auth.ErrInvalidRefreshToken)
}

func TestRefresh_RejectsAccessToken(t *testing.T) {
	ctx := context.Background()
	svc := newRefreshService(t, newMemBlacklist())

	access, _, err := svc.LoginWithToken(ctx, "tok")
	require.NoError(t, err)

	_, _, err = svc.RefreshTokens(ctx, access)
	assert.Error(t, err)
}

// If the used token cannot be recorded, no new pair is returned and the old token stays usable.
func TestRefresh_FailsWhenUsedTokenCannotBeRecorded(t *testing.T) {
	ctx := context.Background()
	bl := newMemBlacklist()
	svc := newRefreshService(t, bl)

	_, refresh, err := svc.LoginWithToken(ctx, "tok")
	require.NoError(t, err)

	bl.addErr = errors.New("store down")
	access2, refresh2, err := svc.RefreshTokens(ctx, refresh)
	assert.ErrorIs(t, err, auth.ErrTokenStoreUnavailable)
	assert.Empty(t, access2)
	assert.Empty(t, refresh2)

	bl.addErr = nil
	_, _, err = svc.RefreshTokens(ctx, refresh)
	assert.NoError(t, err, "the token must still be usable once the store is back")
}

// Concurrent requests with the same refresh token: exactly one gets a new pair.
func TestRefresh_ConcurrentUseOfOneToken(t *testing.T) {
	ctx := context.Background()
	svc := newRefreshService(t, newMemBlacklist())

	_, refresh, err := svc.LoginWithToken(ctx, "tok")
	require.NoError(t, err)

	const n = 20
	var wg sync.WaitGroup
	results := make(chan error, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := svc.RefreshTokens(ctx, refresh)
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
		} else {
			assert.ErrorIs(t, err, auth.ErrInvalidRefreshToken)
		}
	}
	assert.Equal(t, 1, succeeded)
}
