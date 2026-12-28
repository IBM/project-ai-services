package utils

import (
	"crypto/elliptic"
	"crypto/x509"
)

// The platform generates every asymmetric key it owns on NIST P-384: the gateway root CA and
// server key, the worker mTLS keys and the catalog service-token signing key. They are kept here
// so the key, the certificate signature and the JWT algorithm cannot drift apart.
const (
	// KeyCoordinateBytes is the byte length of one P-384 coordinate (and of a JWK "x" or "y").
	KeyCoordinateBytes = 48
	// CSRSignatureAlgorithm is the signature algorithm of a worker CSR.
	CSRSignatureAlgorithm = x509.ECDSAWithSHA384
	// JWTAlgorithm is the JWS "alg" of a service token.
	JWTAlgorithm = "ES384"
	// JWKCurve is the JWK "crv" of a published signing key.
	JWKCurve = "P-384"
)

// KeyCurve returns the elliptic curve of every platform-generated key.
func KeyCurve() elliptic.Curve {
	return elliptic.P384()
}
