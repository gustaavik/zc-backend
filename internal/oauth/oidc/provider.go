// Package oidc implements oauth.Provider with OpenID Connect discovery.
package oidc

import (
	"context"
	"errors"
	"log/slog"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"zencial/internal/oauth"
)

type Config struct {
	Name, Issuer, ClientID, ClientSecret string
	Scopes                               []string
	FormPost                             bool // Apple returns the code by POST
}

type Provider struct {
	cfg      Config
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// Discover sets up every provider with a client id; failures are logged and that provider stays off.
func Discover(ctx context.Context, baseURL string, cfgs []Config) map[string]oauth.Provider {
	out := map[string]oauth.Provider{}
	for _, c := range cfgs {
		if c.ClientID == "" {
			continue
		}
		op, err := oidc.NewProvider(ctx, c.Issuer)
		if err != nil {
			slog.Error("oidc discovery failed", "provider", c.Name, "err", err)
			continue
		}
		out[c.Name] = &Provider{
			cfg: c,
			oauth: oauth2.Config{
				ClientID: c.ClientID, ClientSecret: c.ClientSecret, Endpoint: op.Endpoint(),
				RedirectURL: baseURL + "/api/auth/oauth/" + c.Name + "/callback",
				Scopes:      append([]string{oidc.ScopeOpenID}, c.Scopes...),
			},
			verifier: op.Verifier(&oidc.Config{ClientID: c.ClientID}),
		}
	}
	return out
}

func (p *Provider) AuthURL(state, verifier, nonce string) string {
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)}
	if p.cfg.FormPost {
		opts = append(opts, oauth2.SetAuthURLParam("response_mode", "form_post"))
	}
	return p.oauth.AuthCodeURL(state, opts...)
}

func (p *Provider) Exchange(ctx context.Context, code, verifier, nonce string) (oauth.Claims, error) {
	tok, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return oauth.Claims{}, err
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.verifier.Verify(ctx, raw)
	if err != nil {
		return oauth.Claims{}, err
	}
	if idt.Nonce != nonce {
		return oauth.Claims{}, errors.New("nonce mismatch")
	}
	var c struct {
		Subject       string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"` // Apple sends "true" as a string
		Name          string `json:"name"`
	}
	if err := idt.Claims(&c); err != nil {
		return oauth.Claims{}, err
	}
	return oauth.Claims{Subject: c.Subject, Email: c.Email, Name: c.Name,
		EmailVerified: c.EmailVerified == true || c.EmailVerified == "true"}, nil
}
