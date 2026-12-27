// Package oauth signs people in with Google or Apple and verifies identity with MitID.
// All three are OpenID Connect; MitID goes through an EU broker (Idura/Criipto, Signicat).
package oauth

import (
	"context"
	"time"
)

// Claims is the identity a provider vouches for.
type Claims struct {
	Subject, Email, Name string
	EmailVerified        bool
}

// State is what we remember between sending the user to the provider and their return.
type State struct {
	State, Provider, Verifier, Nonce, Next string
	Invite                                 string  // beta invite code, used only if this creates an account
	LinkUser                               *string // set when a logged-in user links or verifies
	AppChallenge                           string  // base64url SHA-256 of the native app's verifier; "" on the web
	ExpiresAt                              time.Time
}

// AppCode is what the native app gets for its one-time code, given the verifier behind Challenge:
// a session, or the identity to link to LinkUser.
type AppCode struct {
	Challenge, Session, Provider, Subject string
	LinkUser                              *string
}

type Provider interface {
	// AuthURL is where to send the user, with PKCE (S256 of verifier) and the nonce.
	AuthURL(ctx context.Context, state, verifier, nonce string) (string, error)
	// Exchange trades the code for verified claims; it checks the ID token and the nonce.
	Exchange(ctx context.Context, code, verifier, nonce string) (Claims, error)
}

type Repository interface {
	SaveState(ctx context.Context, s State) error
	// TakeState removes and returns an unexpired state; core.ErrNotFound otherwise.
	TakeState(ctx context.Context, state, provider string) (State, error)
	IdentityUser(ctx context.Context, provider, subject string) (string, error)
	AddIdentity(ctx context.Context, provider, subject, user string) error
	// ClaimIdentity links the identity to user unless it is linked already, and returns its owner.
	ClaimIdentity(ctx context.Context, provider, subject, user string) (owner string, err error)
	MarkVerified(ctx context.Context, user string) error
	// UserByEmail also says whether the account has a password.
	UserByEmail(ctx context.Context, email string) (id string, hasPassword bool, err error)
	// CreateUser returns ok false when the handle is taken. It uses up one signup on invite unless it is "";
	// core.Invalid("invite_invalid") when it can't be used.
	CreateUser(ctx context.Context, email, handle, name, invite string) (id string, ok bool, err error)
	SaveAppCode(ctx context.Context, code string, c AppCode, expires time.Time) error
	// TakeAppCode removes and returns an unexpired code; core.ErrNotFound otherwise.
	TakeAppCode(ctx context.Context, code string) (AppCode, error)
}

// Sessions starts a logged-in session (the auth feature).
type Sessions interface {
	NewSession(ctx context.Context, userID string) (string, error)
}
