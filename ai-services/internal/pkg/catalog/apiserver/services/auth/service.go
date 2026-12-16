package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/pbkdf2"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository"
	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/miq"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
)

const (
	hashNumPartitions = 3 // iterations.salt.hash
)

type Service interface {
	Login(ctx context.Context, username, password string) (accessToken, refreshToken string, err error)
	// LoginWithToken exchanges a pre-existing ManageIQ token (e.g. from IBM Power
	// Mission Control) for an internal Catalog API JWT without requiring credentials.
	LoginWithToken(ctx context.Context, miqToken string) (accessToken, refreshToken string, err error)
	Logout(ctx context.Context, accessToken, refreshToken string) error
	RefreshTokens(ctx context.Context, refreshToken string) (newAccess, newRefresh string, err error)
	GetUser(ctx context.Context, id string) (*models.User, error)
}

type service struct {
	users     repository.UserRepository
	tokens    *TokenManager
	blacklist repository.TokenBlacklist
	miqClient miq.Client
}

// NewAuthService creates an auth service without a ManageIQ client (local password mode).
func NewAuthService(users repository.UserRepository, tokens *TokenManager, blacklist repository.TokenBlacklist) Service {
	return &service{users: users, tokens: tokens, blacklist: blacklist}
}

// NewAuthServiceWithMIQ creates an auth service backed by ManageIQ for token passthrough.
func NewAuthServiceWithMIQ(users repository.UserRepository, tokens *TokenManager, blacklist repository.TokenBlacklist, miqClient miq.Client) Service {
	return &service{users: users, tokens: tokens, blacklist: blacklist, miqClient: miqClient}
}

func (s *service) Login(ctx context.Context, username, password string) (string, string, error) {
	u, err := s.users.GetByUserName(ctx, username)
	if err != nil {
		return "", "", ErrInvalidCredentials
	}
	if !verifyPassword(password, u.PasswordHash) {
		return "", "", ErrInvalidCredentials
	}
	access, _, err := s.tokens.GenerateAccessToken(u.ID)
	if err != nil {
		return "", "", err
	}
	refresh, _, err := s.tokens.GenerateRefreshToken(u.ID)
	if err != nil {
		return "", "", err
	}

	return access, refresh, nil
}

// LoginWithToken validates a ManageIQ token by calling the MIQ API, resolves the caller's
// identity and group membership, and issues an internal Catalog API JWT pair.
// This is Flow B: used by IBM Power Mission Control which already holds a MIQ token.
func (s *service) LoginWithToken(ctx context.Context, miqToken string) (string, string, error) {
	if s.miqClient == nil {
		return "", "", errors.New("ManageIQ client not configured")
	}

	info, err := s.miqClient.GetUserByToken(ctx, miqToken)
	if err != nil {
		return "", "", err
	}

	// Seed the in-memory user repo so /auth/me works after token exchange.
	// ID must match the JWT subject (info.ExternalID) so GetByID resolves correctly.
	// The IDP is set here by the server. A ManageIQ identity that collides with a
	// protected user (the bootstrap admin) is refused and gets no catalog token.
	if repo, ok := s.users.(*repository.InMemoryUserRepo); ok {
		if err := repo.Upsert(&models.User{
			ID:       info.ExternalID,
			UserName: info.UserName,
			Name:     info.FullName,
			IDP:      catalogconstants.IDPMIQ,
		}); err != nil {
			return "", "", err
		}
	}

	access, _, err := s.tokens.GenerateAccessToken(info.ExternalID)
	if err != nil {
		return "", "", err
	}
	refresh, _, err := s.tokens.GenerateRefreshToken(info.ExternalID)
	if err != nil {
		return "", "", err
	}

	return access, refresh, nil
}

// Logout invalidates both the refresh token and access token by adding them to the blacklist until their
// natural expiry time. This operation is idempotent - it always succeeds and only blacklists tokens if they
// are valid. Invalid tokens are ignored, making logout safe to call multiple times.
func (s *service) Logout(ctx context.Context, accessToken, refreshToken string) error {
	// If refresh token exists, try to validate and blacklist it
	if refreshToken != "" {
		_, refreshExp, err := s.tokens.ValidateRefreshToken(refreshToken)
		if err == nil {
			s.blacklist.Add(ctx, refreshToken, catalogconstants.TokenTypeRefresh, refreshExp)
		}
	}

	// validate and blacklist access token
	_, accessExp, err := s.tokens.ValidateAccessToken(accessToken)
	if err == nil {
		s.blacklist.Add(ctx, accessToken, catalogconstants.TokenTypeAccess, accessExp)
	}

	return nil
}

// RefreshTokens validates the provided refresh token and, if valid, generates and returns a new access token
// and refresh token pair. A refresh token that was logged out or already used is rejected with
// ErrInvalidRefreshToken. The old refresh token is retired only after the new pair has been generated, and
// the retirement is a single atomic add, so of several concurrent requests with the same token only one
// gets a new pair. If the retirement cannot be recorded the request fails with ErrTokenStoreUnavailable
// and no new pair is returned.
func (s *service) RefreshTokens(ctx context.Context, refreshToken string) (string, string, error) {
	uid, exp, err := s.tokens.ValidateRefreshToken(refreshToken)
	if err != nil {
		return "", "", err
	}

	if s.blacklist.Contains(ctx, refreshToken, catalogconstants.TokenTypeRefresh) {
		return "", "", ErrInvalidRefreshToken
	}

	access, _, err := s.tokens.GenerateAccessToken(uid)
	if err != nil {
		return "", "", err
	}
	newRefresh, _, err := s.tokens.GenerateRefreshToken(uid)
	if err != nil {
		return "", "", err
	}

	// Retire the old refresh token only now, so a failure above leaves it usable.
	added, err := s.blacklist.AddIfAbsent(ctx, refreshToken, catalogconstants.TokenTypeRefresh, exp)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrTokenStoreUnavailable, err)
	}
	if !added {
		return "", "", ErrInvalidRefreshToken
	}

	return access, newRefresh, nil
}

// GetUser retrieves a user by their unique ID. This can be used in various contexts, such as fetching user details.
func (s *service) GetUser(ctx context.Context, id string) (*models.User, error) {
	return s.users.GetByID(ctx, id)
}

// GenerateRandomSecretKey generates a random secret key of the specified length for signing JWT tokens.
func GenerateRandomSecretKey(length int) ([]byte, error) {
	key := make([]byte, length)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("failed to read random bytes: %w", err)
	}

	return key, nil
}

// verifyPassword verifies a password against a PBKDF2 hash.
func verifyPassword(password, encodedHash string) bool {
	parts := strings.Split(encodedHash, ".")
	if len(parts) != hashNumPartitions {
		return false
	}

	iterations, _ := strconv.Atoi(parts[0])
	salt, _ := base64.RawStdEncoding.DecodeString(parts[1])
	hash, _ := base64.RawStdEncoding.DecodeString(parts[2])

	testHash := pbkdf2.Key([]byte(password), salt, iterations, constants.Pbkdf2KeyLen, sha256.New)

	return subtle.ConstantTimeCompare(hash, testHash) == 1
}
