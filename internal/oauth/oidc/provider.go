// Package oidc implements oauth.Provider with OpenID Connect discovery.
package oidc

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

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
	cfg     Config
	baseURL string
	mu      sync.Mutex
	op      *oidc.Provider // nil until discovery has worked
}

// New sets up every provider with a client id. Each fetches its settings when first used, so one that can't be
// reached while the API starts works again as soon as it can.
func New(baseURL string, cfgs []Config) map[string]oauth.Provider {
	out := map[string]oauth.Provider{}
	for _, c := range cfgs {
		if c.ClientID != "" {
			out[c.Name] = &Provider{cfg: c, baseURL: baseURL}
		}
	}
	return out
}

// client is for every call to a provider; the default one has no timeout.
var client = &http.Client{Timeout: 10 * time.Second}

func (p *Provider) discover(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.op == nil {
		op, err := oidc.NewProvider(ctx, p.cfg.Issuer)
		if err != nil {
			return nil, nil, err
		}
		p.op = op
	}
	return p.op, &oauth2.Config{
		ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, Endpoint: p.op.Endpoint(),
		RedirectURL: p.baseURL + "/api/auth/oauth/" + p.cfg.Name + "/callback",
		Scopes:      append([]string{oidc.ScopeOpenID}, p.cfg.Scopes...),
	}, nil
}

func (p *Provider) AuthURL(ctx context.Context, state, verifier, nonce string) (string, error) {
	_, conf, err := p.discover(oidc.ClientContext(ctx, client))
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)}
	if p.cfg.FormPost {
		opts = append(opts, oauth2.SetAuthURLParam("response_mode", "form_post"))
	}
	return conf.AuthCodeURL(state, opts...), nil
}

func (p *Provider) Exchange(ctx context.Context, code, verifier, nonce string) (oauth.Claims, error) {
	ctx = oidc.ClientContext(ctx, client)
	op, conf, err := p.discover(ctx)
	if err != nil {
		return oauth.Claims{}, err
	}
	tok, err := conf.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return oauth.Claims{}, err
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := op.Verifier(&oidc.Config{ClientID: p.cfg.ClientID}).Verify(ctx, raw)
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
