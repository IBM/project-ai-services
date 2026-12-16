package auth

import "errors"

var (
	// ErrInvalidCredential is the single error for every failed credential exchange. It does
	// not say why (malformed, unknown, expired, revoked, wrong secret, service not granted).
	ErrInvalidCredential = errors.New("invalid credential")

	// ErrInvalidCredentials is returned on user login failure.
	ErrInvalidCredentials = errors.New("invalid credentials")

	// ErrInvalidRefreshToken is returned when a refresh token was logged out or already used.
	ErrInvalidRefreshToken = errors.New("invalid refresh token")

	// ErrTokenStoreUnavailable is returned when the used refresh token could not be recorded.
	ErrTokenStoreUnavailable = errors.New("token store unavailable")
)
