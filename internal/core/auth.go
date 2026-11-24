package core

import "context"

// Credentials is what a client presents to authenticate. Kind selects which
// fields are meaningful ("password": Username/Password; "token": Token).
type Credentials struct {
	Kind     string
	Username string
	Password string
	Token    string
	// Source is the client address, used for rate limiting and lockout.
	Source string
}

// AuthProvider turns credentials into a principal (local accounts and
// tokens in M0; TOTP and OIDC later).
//
// Contract for implementers: return an error with CodeUnauthenticated for
// bad credentials without revealing which part was wrong; never log
// passwords or tokens; compare secrets in constant time.
type AuthProvider interface {
	Kind() string
	Authenticate(ctx context.Context, cred Credentials) (Principal, error)
}
