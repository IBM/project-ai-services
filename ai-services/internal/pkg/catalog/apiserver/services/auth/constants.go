package auth

import "time"

const (
	// CatalogTokenIssuer is the `iss` claim of catalog-issued tokens.
	CatalogTokenIssuer = "ai-services-catalog-server"
	// ServiceTokenIssuer is the `iss` claim of service tokens. It matches the catalog's own tokens.
	ServiceTokenIssuer = CatalogTokenIssuer

	// DefaultServiceTokenTTL is the default lifetime of a service token. It equals the ceiling because the chat UI
	// cannot renew a token without a full-page redirect that loses the conversation (DA5).
	DefaultServiceTokenTTL = time.Hour
	// MaxServiceTokenTTL is the ceiling for --service-token-ttl.
	MaxServiceTokenTTL = time.Hour

	// DefaultServiceCredentialTTL is the default lifetime of a per-deployment service credential.
	DefaultServiceCredentialTTL = 365 * 24 * time.Hour

	// InternalSubject is the `sub` of tokens the catalog issues to itself.
	InternalSubject = "catalog"

	// jwksRetiredGrace keeps a retired key in the JWKS long enough for tokens signed with it to expire.
	jwksRetiredGrace = time.Hour
	kidBytes         = 16
	jtiBytes         = 16
	coordinateBytes  = 32 // P-256
	jwtTypeUser      = "user"
	jwtTypeService   = "service"

	credentialSecretBytes = 32
	// credentialRetention is how long expired credential rows are kept before cleanup.
	credentialRetention = 24 * time.Hour
)

// Role vocabulary (design decision D2). Phase 1 only ever issues RoleAdmin.
const (
	RoleAdmin = "admin"
	RoleWrite = "write"
	RoleRead  = "read"
)
