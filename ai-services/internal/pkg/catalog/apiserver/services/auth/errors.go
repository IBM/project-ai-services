package auth

import "errors"

var (
	// ErrInvalidCredential is the single error for every failed credential exchange. It does
	// not say why (malformed, unknown, expired, revoked, wrong secret, service not granted).
	ErrInvalidCredential = errors.New("invalid credential")

	// ErrInvalidCredentials is returned on user login failure.
	ErrInvalidCredentials = errors.New("invalid credentials")
)
