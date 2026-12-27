package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"zencial/internal/core"
	"zencial/internal/invites"
)

const mitid = "mitid"

type Service struct {
	Repo       Repository
	Sessions   Sessions
	Providers  map[string]Provider // only the configured ones
	InviteOnly bool                // beta: a new account needs an invite code
}

func (s *Service) Names() []string {
	names := []string{}
	for n := range s.Providers {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func (s *Service) Has(name string) bool { return s.Providers[name] != nil }

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// safeNext only allows local paths, so the flow can't be used as an open redirect.
func safeNext(n string) string {
	if !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") || strings.HasPrefix(n, "/\\") {
		return "/"
	}
	return n
}

// Start returns the provider URL to send the user to, and the state that must come back from the same browser. me is "" for a login.
// invite is kept for the callback, in case the login turns out to be a signup.
// appChallenge is set by the native app (base64url SHA-256, 43 chars), "" on the web.
func (s *Service) Start(ctx context.Context, name, me, next, invite, appChallenge string) (url, state string, err error) {
	p := s.Providers[name]
	if p == nil {
		return "", "", core.ErrNotFound
	}
	if name == mitid && me == "" {
		return "", "", core.ErrUnauthorized // MitID only verifies an existing account
	}
	st := State{State: random(24), Provider: name, Verifier: random(32), Nonce: random(24), Next: safeNext(next),
		Invite: invites.Normalize(invite), AppChallenge: appChallenge, ExpiresAt: time.Now().Add(10 * time.Minute)}
	if len(appChallenge) > 64 {
		return "", "", core.Invalid("invalid")
	}
	if me != "" {
		st.LinkUser = &me
	}
	url, err = p.AuthURL(ctx, st.State, st.Verifier, st.Nonce)
	if err != nil {
		slog.Error("oauth provider unavailable", "provider", name, "err", err)
		return "", "", core.Invalid("oauth_failed")
	}
	return url, st.State, s.Repo.SaveState(ctx, st)
}

type Callback struct {
	State, Code, Error string
	Name               string // from Apple's form post; used when the ID token has none
	Browser            string // the state this browser started with, from its cookie; "" without one
}

// Result says where to send the user. Session is set when they were logged in.
type Result struct {
	Next    string
	Linking bool // a logged-in user linking or verifying: failures go back to settings
	Session string
	App     bool   // started by the native app: go back to it, not the website
	AppCode string // for the app instead of Session: redeemed with Exchange
}

func (s *Service) Callback(ctx context.Context, name string, in Callback) (Result, error) {
	p := s.Providers[name]
	if p == nil {
		return Result{}, core.ErrNotFound
	}
	st, err := s.Repo.TakeState(ctx, in.State, name)
	if errors.Is(err, core.ErrNotFound) {
		return Result{}, core.Invalid("oauth_expired")
	}
	if err != nil {
		return Result{}, err
	}
	res := Result{Next: st.Next, Linking: st.LinkUser != nil, App: st.AppChallenge != ""}
	// Someone else's link: finishing it would tie this person's identity to the account of whoever started it.
	// The app's browser has no cookie; there, only the app that started can redeem the code.
	if !res.App && in.Browser != st.State {
		return res, core.Invalid("oauth_expired")
	}
	if in.Error != "" {
		return res, core.Invalid("oauth_cancelled")
	}
	c, err := p.Exchange(ctx, in.Code, st.Verifier, st.Nonce)
	if err != nil || c.Subject == "" {
		slog.Warn("oauth exchange failed", "provider", name, "err", err)
		return res, core.Invalid("oauth_failed")
	}
	if c.Name == "" {
		c.Name = in.Name
	}
	if res.App && st.LinkUser != nil {
		err = s.appCode(ctx, &res, AppCode{Challenge: st.AppChallenge, Provider: name, Subject: c.Subject, LinkUser: st.LinkUser})
		return res, err
	}
	if name == mitid {
		return res, s.verify(ctx, c, st.LinkUser)
	}
	userID, err := s.findOrCreate(ctx, name, c, st.LinkUser, st.Invite)
	if err != nil {
		return res, err
	}
	if st.LinkUser == nil {
		res.Session, err = s.Sessions.NewSession(ctx, userID)
	}
	if err == nil && res.App && res.Session != "" {
		err = s.appCode(ctx, &res, AppCode{Challenge: st.AppChallenge, Session: res.Session})
		res.Session = ""
	}
	return res, err
}

func (s *Service) appCode(ctx context.Context, res *Result, c AppCode) error {
	res.AppCode = random(24)
	return s.Repo.SaveAppCode(ctx, res.AppCode, c, time.Now().Add(2*time.Minute))
}

// Exchange redeems the app's one-time code, given the verifier behind the challenge. It returns the new session,
// or "" when the code linked or verified an identity for a user who is logged in already.
func (s *Service) Exchange(ctx context.Context, code, verifier string) (string, error) {
	c, err := s.Repo.TakeAppCode(ctx, code)
	if errors.Is(err, core.ErrNotFound) {
		return "", core.Invalid("oauth_expired")
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(c.Challenge)) != 1 {
		return "", core.Invalid("oauth_failed")
	}
	switch {
	case c.LinkUser == nil:
		return c.Session, nil
	case c.Provider == mitid:
		return "", s.verify(ctx, Claims{Subject: c.Subject}, c.LinkUser)
	}
	_, err = s.findOrCreate(ctx, c.Provider, Claims{Subject: c.Subject}, c.LinkUser, "")
	return "", err
}

// verify marks the account as a verified person. One person, one verified account.
func (s *Service) verify(ctx context.Context, c Claims, user *string) error {
	if user == nil {
		return core.Invalid("oauth_failed")
	}
	owner, err := s.Repo.ClaimIdentity(ctx, mitid, c.Subject, *user)
	if err != nil {
		return err
	}
	if owner != *user {
		return core.Conflict("mitid_in_use")
	}
	return s.Repo.MarkVerified(ctx, *user)
}

// findOrCreate maps a provider identity to a user: existing link, explicit link,
// same verified email, or a new account.
func (s *Service) findOrCreate(ctx context.Context, provider string, c Claims, link *string, invite string) (string, error) {
	id, err := s.Repo.IdentityUser(ctx, provider, c.Subject)
	if err == nil {
		if link != nil && *link != id {
			return "", core.Conflict("oauth_in_use")
		}
		return id, nil
	}
	if !errors.Is(err, core.ErrNotFound) {
		return "", err
	}
	switch {
	case link != nil:
		id = *link
	case c.Email != "" && c.EmailVerified:
		var hasPassword bool
		id, hasPassword, err = s.Repo.UserByEmail(ctx, c.Email)
		if errors.Is(err, core.ErrNotFound) {
			id, err = s.createUser(ctx, c, invite)
		}
		if err != nil {
			return "", err
		}
		// Password signups never prove the email, so anyone could have opened this account first.
		// The owner logs in with the password and links the provider from settings instead.
		if hasPassword {
			return "", core.Conflict("email_in_use")
		}
	default:
		return "", core.Invalid("oauth_no_email")
	}
	return id, s.Repo.AddIdentity(ctx, provider, c.Subject, id)
}

var notHandle = regexp.MustCompile(`[^A-Za-z0-9_]`)

// createUser picks a handle from the email's local part, adding a number if it's taken.
func (s *Service) createUser(ctx context.Context, c Claims, invite string) (string, error) {
	if !s.InviteOnly {
		invite = ""
	} else if invite == "" {
		return "", core.Invalid("invite_required")
	}
	local, _, _ := strings.Cut(c.Email, "@")
	base := notHandle.ReplaceAllString(local, "")
	if len(base) < 3 {
		base += "user"
	}
	if len(base) > 24 {
		base = base[:24]
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		name = local
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	for i := range 5 {
		handle := base
		if i > 0 {
			handle = fmt.Sprintf("%s_%d", base, time.Now().UnixNano()%10000)
		}
		id, ok, err := s.Repo.CreateUser(ctx, c.Email, handle, name, invite)
		if err != nil || ok {
			return id, err
		}
	}
	return "", errors.New("could not pick a free handle")
}
