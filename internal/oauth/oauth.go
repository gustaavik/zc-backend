// Package oauth signs people in with Google or Apple and verifies identity with MitID.
// All three are OpenID Connect; MitID goes through an EU broker (Idura/Criipto, Signicat).
package oauth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"zencial/internal/auth"
	"zencial/internal/httpx"
)

type ProviderConfig struct {
	Name, Issuer, ClientID, ClientSecret string
	Scopes                               []string
	FormPost                             bool // Apple returns the code by POST
}

type provider struct {
	cfg      ProviderConfig
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
}

type Service struct {
	DB           *pgxpool.Pool
	Auth         *auth.Service
	BaseURL      string // public site, e.g. https://zencial.net
	SecureCookie bool
	providers    map[string]*provider
}

// Configure discovers each provider with a client id; others stay disabled.
func (s *Service) Configure(ctx context.Context, cfgs []ProviderConfig) {
	s.providers = map[string]*provider{}
	for _, c := range cfgs {
		if c.ClientID == "" {
			continue
		}
		op, err := oidc.NewProvider(ctx, c.Issuer)
		if err != nil {
			slog.Error("oidc discovery failed", "provider", c.Name, "err", err)
			continue
		}
		s.providers[c.Name] = &provider{
			cfg: c,
			oauth: oauth2.Config{
				ClientID: c.ClientID, ClientSecret: c.ClientSecret, Endpoint: op.Endpoint(),
				RedirectURL: s.BaseURL + "/api/auth/oauth/" + c.Name + "/callback",
				Scopes:      append([]string{oidc.ScopeOpenID}, c.Scopes...),
			},
			verifier: op.Verifier(&oidc.Config{ClientID: c.ClientID}),
		}
	}
}

func (s *Service) Routes(r chi.Router) {
	r.Get("/providers", func(w http.ResponseWriter, r *http.Request) {
		names := []string{}
		for n := range s.providers {
			names = append(names, n)
		}
		httpx.JSON(w, 200, names)
	})
	r.Get("/oauth/{provider}", httpx.Handler(s.start).ServeHTTP)
	r.Get("/oauth/{provider}/callback", httpx.Handler(s.callback).ServeHTTP)
	r.Post("/oauth/{provider}/callback", httpx.Handler(s.callback).ServeHTTP)
}

func random() string {
	b := make([]byte, 24)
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

func (s *Service) start(w http.ResponseWriter, r *http.Request) error {
	p := s.providers[chi.URLParam(r, "provider")]
	if p == nil {
		return httpx.ErrNotFound
	}
	me := auth.UserID(r.Context())
	if p.cfg.Name == "mitid" && me == "" {
		return httpx.ErrUnauthorized // MitID only verifies an existing account
	}
	state, verifier, nonce := random(), oauth2.GenerateVerifier(), random()
	var link *string
	if me != "" {
		link = &me
	}
	if _, err := s.DB.Exec(r.Context(), `insert into oauth_states (state, provider, verifier, nonce, link_user, next, expires_at)
		values ($1, $2, $3, $4, $5, $6, now() + interval '10 minutes')`,
		state, p.cfg.Name, verifier, nonce, link, safeNext(r.URL.Query().Get("next"))); err != nil {
		return err
	}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)}
	if p.cfg.FormPost {
		opts = append(opts, oauth2.SetAuthURLParam("response_mode", "form_post"))
	}
	http.Redirect(w, r, p.oauth.AuthCodeURL(state, opts...), http.StatusFound)
	return nil
}

type claims struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"` // Apple sends "true" as a string
	Name          string `json:"name"`
}

func (c claims) verified() bool { return c.EmailVerified == true || c.EmailVerified == "true" }

func (s *Service) callback(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	p := s.providers[chi.URLParam(r, "provider")]
	if p == nil {
		return httpx.ErrNotFound
	}
	r.ParseForm() // Apple posts the code; others use the query string
	var verifier, nonce, next string
	var link *string
	err := s.DB.QueryRow(ctx, `delete from oauth_states where state = $1 and provider = $2 and expires_at > now()
		returning verifier, nonce, link_user, next`, r.Form.Get("state"), p.cfg.Name).Scan(&verifier, &nonce, &link, &next)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.fail(w, r, "oauth_expired")
	}
	if err != nil {
		return err
	}
	if link != nil {
		r = r.WithContext(context.WithValue(r.Context(), failToKey{}, "/settings")) // logged-in flows report back to settings
	}
	if r.Form.Get("error") != "" {
		return s.fail(w, r, "oauth_cancelled")
	}
	tok, err := p.oauth.Exchange(ctx, r.Form.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		slog.Warn("oauth exchange failed", "provider", p.cfg.Name, "err", err)
		return s.fail(w, r, "oauth_failed")
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.verifier.Verify(ctx, raw)
	if err != nil || idt.Nonce != nonce {
		return s.fail(w, r, "oauth_failed")
	}
	var c claims
	if err := idt.Claims(&c); err != nil || c.Subject == "" {
		return s.fail(w, r, "oauth_failed")
	}

	if p.cfg.Name == "mitid" {
		if link == nil {
			return s.fail(w, r, "oauth_failed")
		}
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `insert into oauth_identities (provider, subject, user_id) values ('mitid', $1, $2)
				on conflict (provider, subject) do nothing`, c.Subject, *link); err != nil {
				return err
			}
			var owner string
			if err := tx.QueryRow(ctx, `select user_id from oauth_identities where provider = 'mitid' and subject = $1`, c.Subject).Scan(&owner); err != nil {
				return err
			}
			if owner != *link {
				return httpx.Conflict("mitid_in_use") // one person, one verified account
			}
			_, err := tx.Exec(ctx, `update users set verified_at = coalesce(verified_at, now()) where id = $1`, *link)
			return err
		})
		if err != nil {
			var he *httpx.Error
			if errors.As(err, &he) {
				return s.fail(w, r, he.Code)
			}
			return err
		}
		http.Redirect(w, r, s.BaseURL+next, http.StatusSeeOther)
		return nil
	}

	userID, err := s.findOrCreate(ctx, p.cfg.Name, c, link)
	if err != nil {
		var he *httpx.Error
		if errors.As(err, &he) {
			return s.fail(w, r, he.Code)
		}
		return err
	}
	if link == nil {
		token, err := s.Auth.NewSession(ctx, userID)
		if err != nil {
			return err
		}
		http.SetCookie(w, &http.Cookie{Name: auth.CookieName, Value: token, Path: "/", MaxAge: int(auth.SessionTTL.Seconds()),
			HttpOnly: true, Secure: s.SecureCookie, SameSite: http.SameSiteLaxMode})
	}
	http.Redirect(w, r, s.BaseURL+next, http.StatusSeeOther)
	return nil
}

type failToKey struct{}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, code string) error {
	dest, _ := r.Context().Value(failToKey{}).(string)
	if dest == "" {
		dest = "/login"
	}
	http.Redirect(w, r, s.BaseURL+dest+"?error="+code, http.StatusSeeOther)
	return nil
}

var notHandle = regexp.MustCompile(`[^A-Za-z0-9_]`)

// findOrCreate maps a provider identity to a user: existing link, explicit link,
// same verified email, or a new account.
func (s *Service) findOrCreate(ctx context.Context, prov string, c claims, link *string) (id string, err error) {
	err = s.DB.QueryRow(ctx, `select user_id from oauth_identities where provider = $1 and subject = $2`, prov, c.Subject).Scan(&id)
	if err == nil {
		if link != nil && *link != id {
			return "", httpx.Conflict("oauth_in_use")
		}
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	switch {
	case link != nil:
		id = *link
	case c.Email != "" && c.verified():
		err = s.DB.QueryRow(ctx, `select id from users where email = $1`, c.Email).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			id, err = s.createUser(ctx, c)
		}
		if err != nil {
			return "", err
		}
	default:
		return "", httpx.Invalid("oauth_no_email")
	}
	_, err = s.DB.Exec(ctx, `insert into oauth_identities (provider, subject, user_id) values ($1, $2, $3)`, prov, c.Subject, id)
	return id, err
}

func (s *Service) createUser(ctx context.Context, c claims) (string, error) {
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
	for i := 0; i < 5; i++ {
		handle := base
		if i > 0 {
			handle = fmt.Sprintf("%s_%d", base, time.Now().UnixNano()%10000)
		}
		var id string
		err := s.DB.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, $3)
			on conflict (handle) do nothing returning id`, c.Email, handle, name).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	return "", errors.New("could not pick a free handle")
}
