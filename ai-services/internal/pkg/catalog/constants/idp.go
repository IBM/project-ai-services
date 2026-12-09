package constants

// Identity provider (IDP) names recorded on a catalog user and carried in the `idp` claim of tokens.
// They live here, not in the auth package, because the user model and repository need them and
// auth imports both.
const (
	// IDPLocal is the identity provider of users authenticated by the catalog itself.
	IDPLocal = "local"
	// IDPMIQ is the identity provider of users authenticated by ManageIQ.
	IDPMIQ = "miq"
	// IDPInternal is the `idp` claim of tokens the catalog issues to itself. No user has it.
	IDPInternal = "internal"
)
