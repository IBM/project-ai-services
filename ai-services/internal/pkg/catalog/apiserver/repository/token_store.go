package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

// TokenBlacklist defines the interface for managing revoked tokens. It allows adding tokens to the blacklist
// with their expiry times and checking if a token is currently blacklisted.
type TokenBlacklist interface {
	Add(ctx context.Context, token string, tokenType string, exp time.Time)
	// AddIfAbsent adds the token and reports whether this call added it. It returns false, nil when the
	// token was already present, and an error when the write fails.
	AddIfAbsent(ctx context.Context, token string, tokenType string, exp time.Time) (bool, error)
	Contains(ctx context.Context, token string, tokenType string) bool
	Stop()
}

// HashToken creates a SHA-256 hash of the token for secure storage.
func HashToken(token string) string {
	hash := sha256.Sum256([]byte(token))

	return hex.EncodeToString(hash[:])
}

// DBTokenBlacklist is a database-backed implementation of TokenBlacklist.
// It stores revoked tokens in PostgreSQL with SHA-256 hashing for security.
// Suitable for multi-instance deployments.
type DBTokenBlacklist struct {
	repo   repository.TokenBlacklistRepository
	stopCh chan struct{}
}

// NewDBTokenBlacklist creates a new database-backed token blacklist and starts the cleanup goroutine.
func NewDBTokenBlacklist(repo repository.TokenBlacklistRepository) *DBTokenBlacklist {
	b := &DBTokenBlacklist{
		repo:   repo,
		stopCh: make(chan struct{}),
	}
	go b.gc()

	return b
}

// Add adds a token to the blacklist with its expiry time.
// The token is hashed using SHA-256 before storage for security.
func (b *DBTokenBlacklist) Add(ctx context.Context, token string, tokenType string, exp time.Time) {
	tokenHash := HashToken(token)

	if err := b.repo.Add(ctx, tokenHash, models.TokenType(tokenType), exp); err != nil {
		logger.ErrorfCtx(ctx, "failed to add token to blacklist: %v", err)
	}
}

// AddIfAbsent adds the token to the blacklist only if it is not already there. It reports whether
// this call added it, so concurrent callers presenting the same token cannot all succeed.
func (b *DBTokenBlacklist) AddIfAbsent(ctx context.Context, token string, tokenType string, exp time.Time) (bool, error) {
	return b.repo.AddIfAbsent(ctx, HashToken(token), models.TokenType(tokenType), exp)
}

// Contains checks if the provided token is in the blacklist and has not yet expired.
func (b *DBTokenBlacklist) Contains(ctx context.Context, token string, tokenType string) bool {
	tokenHash := HashToken(token)

	exists, err := b.repo.Contains(ctx, tokenHash, models.TokenType(tokenType))
	if err != nil {
		logger.ErrorfCtx(ctx, "failed to check token blacklist: %v", err)

		return false
	}

	return exists
}

// Stop signals the cleanup goroutine to stop.
func (b *DBTokenBlacklist) Stop() {
	close(b.stopCh)
}

// gc runs periodically to clean up expired tokens from the database.
func (b *DBTokenBlacklist) gc() {
	const cleanupInterval = 5 * time.Minute
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-b.stopCh:
			return
		case <-ticker.C:
			ctx := context.Background()
			if err := b.repo.CleanupExpired(ctx); err != nil {
				logger.ErrorfCtx(ctx, "failed to cleanup expired tokens: %v", err)
			}
		}
	}
}

// NoopTokenBlacklist is a no-op implementation of TokenBlacklist for use in tests.
type NoopTokenBlacklist struct{}

func (n *NoopTokenBlacklist) Add(_ context.Context, _ string, _ string, _ time.Time) {}
func (n *NoopTokenBlacklist) Contains(_ context.Context, _ string, _ string) bool    { return false }
func (n *NoopTokenBlacklist) Stop()                                                  {}

func (n *NoopTokenBlacklist) AddIfAbsent(_ context.Context, _ string, _ string, _ time.Time) (bool, error) {
	return true, nil
}

// Made with Bob
