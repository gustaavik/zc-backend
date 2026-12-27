package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"zencial/internal/core"
	"zencial/internal/invites"
)

type Service struct {
	Repo       Repository
	Mail       Mailer
	BaseURL    string
	InviteOnly bool // beta: a new account needs an invite code
	// Disconnect ends the user's live connections after a password reset; nil does nothing.
	Disconnect func(userID string)
}

var handleRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,30}$`)

func validPassword(pw string) error {
	if n := utf8.RuneCountInString(pw); n < 10 || n > 200 {
		return core.Invalid("password_length")
	}
	return nil
}

// ValidName checks a username and a trimmed display name.
func ValidName(handle, displayName string) error {
	if !handleRe.MatchString(handle) {
		return core.Invalid("handle_invalid")
	}
	if displayName == "" || utf8.RuneCountInString(displayName) > 80 {
		return core.Invalid("name_invalid")
	}
	return nil
}

// Signup creates the account and returns a session token.
func (s *Service) Signup(ctx context.Context, in Signup) (token string, err error) {
	in.Email = strings.TrimSpace(in.Email)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if _, err := mail.ParseAddress(in.Email); err != nil || strings.ContainsAny(in.Email, "<> ") {
		return "", core.Invalid("email_invalid")
	}
	if err := ValidName(in.Handle, in.DisplayName); err != nil {
		return "", err
	}
	if err := validPassword(in.Password); err != nil {
		return "", err
	}
	if !in.AcceptTerms {
		return "", core.Invalid("terms_required")
	}
	invite := ""
	if s.InviteOnly {
		if invite = invites.Normalize(in.Invite); invite == "" {
			return "", core.Invalid("invite_required")
		}
	}
	if in.Locale != "en" {
		in.Locale = "da"
	}
	id, err := s.Repo.CreateUser(ctx, in.Email, HashPassword(in.Password), in.Handle, in.DisplayName, in.Locale, invite)
	if err != nil {
		return "", err // conflict "email_taken" or "handle_taken"
	}
	// A mail outage mustn't block signup: the user can ask for a new link from the banner.
	go func() {
		if err := s.sendVerification(context.WithoutCancel(ctx), id, in.Email); err != nil {
			slog.Error("verification email failed", "user", id, "err", err)
		}
	}()
	return s.NewSession(ctx, id)
}

func (s *Service) sendVerification(ctx context.Context, userID, email string) error {
	token := newToken()
	if err := s.Repo.CreateVerification(ctx, hashToken(token), userID, time.Now().Add(verifyTTL)); err != nil {
		return err
	}
	link := fmt.Sprintf("%s/verify?token=%s", s.BaseURL, token)
	return s.Mail.Send(email, "Zencial: bekræft din e-mail / confirm your email",
		"Brug linket for at bekræfte din e-mailadresse (gælder i 48 timer):\nUse this link to confirm your email address (valid for 48 hours):\n\n"+link+"\n")
}

// ResendVerification mails a fresh link, unless the email is already confirmed.
func (s *Service) ResendVerification(ctx context.Context, userID string) error {
	email, verified, err := s.Repo.EmailStatus(ctx, userID)
	if err != nil || verified {
		return err
	}
	return s.sendVerification(ctx, userID, email)
}

func (s *Service) VerifyEmail(ctx context.Context, token string) error {
	err := s.Repo.ConsumeVerification(ctx, hashToken(token))
	if errors.Is(err, core.ErrNotFound) {
		return core.Invalid("verify_expired")
	}
	return err
}

func (s *Service) Login(ctx context.Context, email, password string) (string, error) {
	id, hash, err := s.Repo.UserByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, core.ErrNotFound) {
		CheckPassword(password, dummyHash)
		return "", core.Invalid("bad_credentials")
	}
	if err != nil {
		return "", err
	}
	if hash == "" || !CheckPassword(password, hash) {
		return "", core.Invalid("bad_credentials")
	}
	return s.NewSession(ctx, id)
}

func (s *Service) Logout(ctx context.Context, token string) error {
	return s.Repo.DeleteSession(ctx, hashToken(token))
}

// Authenticate returns the user id for a session token, or "" if invalid. An error means we couldn't tell.
func (s *Service) Authenticate(ctx context.Context, token string) (string, error) {
	id, err := s.Repo.SessionUser(ctx, hashToken(token))
	if errors.Is(err, core.ErrNotFound) {
		return "", nil
	}
	return id, err
}

// NewSession starts a session for a user who signed in some way (password or OAuth).
func (s *Service) NewSession(ctx context.Context, userID string) (string, error) {
	token := newToken()
	return token, s.Repo.CreateSession(ctx, hashToken(token), userID, time.Now().Add(SessionTTL))
}

// RequestReset always succeeds, and mails in the background, so neither its answer nor its timing tells whether an account exists.
func (s *Service) RequestReset(ctx context.Context, email string) error {
	id, _, err := s.Repo.UserByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, core.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	go func() {
		if err := s.sendReset(context.WithoutCancel(ctx), id, email); err != nil {
			slog.Error("reset email failed", "user", id, "err", err)
		}
	}()
	return nil
}

func (s *Service) sendReset(ctx context.Context, userID, email string) error {
	token := newToken()
	if err := s.Repo.CreateReset(ctx, hashToken(token), userID, time.Now().Add(resetTTL)); err != nil {
		return err
	}
	link := fmt.Sprintf("%s/reset?token=%s", s.BaseURL, token)
	return s.Mail.Send(email, "Zencial: nulstil adgangskode / reset password",
		"Brug linket for at vælge en ny adgangskode (gælder i 1 time):\nUse this link to choose a new password (valid for 1 hour):\n\n"+link+"\n")
}

func (s *Service) ResetPassword(ctx context.Context, token, password string) error {
	if err := validPassword(password); err != nil {
		return err
	}
	id, err := s.Repo.ConsumeReset(ctx, hashToken(token))
	if errors.Is(err, core.ErrNotFound) {
		return core.Invalid("reset_expired")
	}
	if err != nil {
		return err
	}
	if err := s.Repo.SetPassword(ctx, id, HashPassword(password)); err != nil {
		return err
	}
	if s.Disconnect != nil {
		s.Disconnect(id)
	}
	return nil
}

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}
