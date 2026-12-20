// Package auth handles signup, login, sessions and password resets.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"zencial/internal/httpx"
)

const (
	SessionTTL = 30 * 24 * time.Hour
	resetTTL   = time.Hour
)

type Store interface {
	CreateUser(ctx context.Context, email, hash, handle, name, locale string) (string, error)
	UserByEmail(ctx context.Context, email string) (id, hash string, err error)
	CreateSession(ctx context.Context, tokenHash []byte, userID string, exp time.Time) error
	SessionUser(ctx context.Context, tokenHash []byte) (string, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
	CreateReset(ctx context.Context, tokenHash []byte, userID string, exp time.Time) error
	ConsumeReset(ctx context.Context, tokenHash []byte) (string, error)
	SetPassword(ctx context.Context, userID, hash string) error
}

type Mailer interface {
	Send(to, subject, body string) error
}

type Service struct {
	Store   Store
	Mail    Mailer
	BaseURL string
}

var handleRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,30}$`)

type SignupInput struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name"`
	Locale      string `json:"locale"`
}

func validPassword(pw string) error {
	if n := utf8.RuneCountInString(pw); n < 10 || n > 200 {
		return httpx.Invalid("password_length")
	}
	return nil
}

func (s *Service) Signup(ctx context.Context, in SignupInput) (token string, err error) {
	in.Email = strings.TrimSpace(in.Email)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if _, err := mail.ParseAddress(in.Email); err != nil || strings.ContainsAny(in.Email, "<> ") {
		return "", httpx.Invalid("email_invalid")
	}
	if !handleRe.MatchString(in.Handle) {
		return "", httpx.Invalid("handle_invalid")
	}
	if in.DisplayName == "" || utf8.RuneCountInString(in.DisplayName) > 80 {
		return "", httpx.Invalid("name_invalid")
	}
	if err := validPassword(in.Password); err != nil {
		return "", err
	}
	if in.Locale != "en" {
		in.Locale = "da"
	}
	id, err := s.Store.CreateUser(ctx, in.Email, HashPassword(in.Password), in.Handle, in.DisplayName, in.Locale)
	if err != nil {
		return "", err // unique violation → 409 "taken"
	}
	return s.newSession(ctx, id)
}

func (s *Service) Login(ctx context.Context, email, password string) (string, error) {
	id, hash, err := s.Store.UserByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, pgx.ErrNoRows) {
		CheckPassword(password, dummyHash)
		return "", httpx.Invalid("bad_credentials")
	}
	if err != nil {
		return "", err
	}
	if hash == "" || !CheckPassword(password, hash) {
		return "", httpx.Invalid("bad_credentials")
	}
	return s.newSession(ctx, id)
}

func (s *Service) Logout(ctx context.Context, token string) error {
	return s.Store.DeleteSession(ctx, hashToken(token))
}

// Authenticate returns the user id for a session token, or "" if invalid.
func (s *Service) Authenticate(ctx context.Context, token string) string {
	if token == "" {
		return ""
	}
	id, _ := s.Store.SessionUser(ctx, hashToken(token))
	return id
}

// NewSession is exported for other login methods (OAuth).
func (s *Service) NewSession(ctx context.Context, userID string) (string, error) {
	return s.newSession(ctx, userID)
}

func (s *Service) newSession(ctx context.Context, userID string) (string, error) {
	token := newToken()
	return token, s.Store.CreateSession(ctx, hashToken(token), userID, time.Now().Add(SessionTTL))
}

// RequestReset always succeeds so it can't be used to probe for accounts.
func (s *Service) RequestReset(ctx context.Context, email string) error {
	id, _, err := s.Store.UserByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	token := newToken()
	if err := s.Store.CreateReset(ctx, hashToken(token), id, time.Now().Add(resetTTL)); err != nil {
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
	id, err := s.Store.ConsumeReset(ctx, hashToken(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.Invalid("reset_expired")
	}
	if err != nil {
		return err
	}
	return s.Store.SetPassword(ctx, id, HashPassword(password))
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
