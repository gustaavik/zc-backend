package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"zencial/internal/core"
)

type fakeRepo struct {
	Repository  // methods the test doesn't reach panic
	hasPassword bool
	linked      bool
}

func (f *fakeRepo) TakeState(context.Context, string, string) (State, error) { return State{}, nil }
func (f *fakeRepo) IdentityUser(context.Context, string, string) (string, error) {
	return "", core.ErrNotFound
}
func (f *fakeRepo) UserByEmail(context.Context, string) (string, bool, error) {
	return "u1", f.hasPassword, nil
}
func (f *fakeRepo) AddIdentity(context.Context, string, string, string) error {
	f.linked = true
	return nil
}

type fakeProvider struct{ Provider }

func (fakeProvider) Exchange(context.Context, string, string, string) (Claims, error) {
	return Claims{Subject: "g1", Email: "victim@example.dk", EmailVerified: true}, nil
}

type fakeSessions struct{}

func (fakeSessions) NewSession(context.Context, string) (string, error) { return "tok", nil }

// A password account may have been opened by someone else with this email, so OAuth must not join it.
func TestOAuthDoesNotJoinPasswordAccounts(t *testing.T) {
	for _, hasPassword := range []bool{true, false} {
		repo := &fakeRepo{hasPassword: hasPassword}
		s := &Service{Repo: repo, Sessions: fakeSessions{}, Providers: map[string]Provider{"google": fakeProvider{}}}
		res, err := s.Callback(context.Background(), "google", Callback{State: "s", Code: "c"})
		var ce *core.Error
		switch {
		case hasPassword && (!errors.As(err, &ce) || ce.Code != "email_in_use" || repo.linked || res.Session != ""):
			t.Errorf("password account: err %v, linked %v, session %q", err, repo.linked, res.Session)
		case !hasPassword && (err != nil || !repo.linked || res.Session == ""):
			t.Errorf("passwordless account: err %v, linked %v", err, repo.linked)
		}
	}
}

type appRepo struct {
	fakeRepo
	codes map[string]AppCode
	link  *string
}

func (f *appRepo) TakeState(context.Context, string, string) (State, error) {
	sum := sha256.Sum256([]byte("verifier"))
	return State{AppChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), LinkUser: f.link}, nil
}
func (f *appRepo) SaveAppCode(_ context.Context, code string, c AppCode, _ time.Time) error {
	f.codes[code] = c
	return nil
}
func (f *appRepo) TakeAppCode(_ context.Context, code string) (AppCode, error) {
	c, ok := f.codes[code]
	if !ok {
		return AppCode{}, core.ErrNotFound
	}
	delete(f.codes, code)
	return c, nil
}

// The app gets a one-time code, never the session in the redirect, and only the right verifier redeems it.
func TestAppCodeNeedsVerifier(t *testing.T) {
	repo := &appRepo{codes: map[string]AppCode{}}
	s := &Service{Repo: repo, Sessions: fakeSessions{}, Providers: map[string]Provider{"google": fakeProvider{}}}
	res, err := s.Callback(context.Background(), "google", Callback{State: "s", Code: "c"})
	if err != nil || !res.App || res.Session != "" || res.AppCode == "" {
		t.Fatalf("callback: %+v, %v", res, err)
	}
	if _, err := s.Exchange(context.Background(), res.AppCode, "wrong"); err == nil {
		t.Error("wrong verifier accepted")
	}
	res, _ = s.Callback(context.Background(), "google", Callback{State: "s", Code: "c"})
	if tok, err := s.Exchange(context.Background(), res.AppCode, "verifier"); err != nil || tok != "tok" {
		t.Errorf("exchange: %q, %v", tok, err)
	}
	if _, err := s.Exchange(context.Background(), res.AppCode, "verifier"); err == nil {
		t.Error("code redeemed twice")
	}
}

type stateRepo struct{ fakeRepo }

func (*stateRepo) TakeState(context.Context, string, string) (State, error) {
	me := "attacker"
	return State{State: "s", LinkUser: &me}, nil
}

// Someone lured into finishing a link they didn't start must not end up tied to the starter's account.
func TestLinkNeedsTheBrowserThatStartedIt(t *testing.T) {
	repo := &stateRepo{}
	s := &Service{Repo: repo, Providers: map[string]Provider{"google": fakeProvider{}}}
	for _, browser := range []string{"", "other"} {
		if _, err := s.Callback(context.Background(), "google", Callback{State: "s", Code: "c", Browser: browser}); err == nil || repo.linked {
			t.Fatalf("cookie %q: err %v, linked %v", browser, err, repo.linked)
		}
	}
	if _, err := s.Callback(context.Background(), "google", Callback{State: "s", Code: "c", Browser: "s"}); err != nil || !repo.linked {
		t.Fatalf("own flow: err %v, linked %v", err, repo.linked)
	}
}

// The app's browser has no cookie, so nothing is linked until the app that started redeems the code.
func TestAppLinksOnExchange(t *testing.T) {
	me := "u1"
	repo := &appRepo{codes: map[string]AppCode{}, link: &me}
	s := &Service{Repo: repo, Providers: map[string]Provider{"google": fakeProvider{}}}
	res, err := s.Callback(context.Background(), "google", Callback{State: "s", Code: "c"})
	if err != nil || res.AppCode == "" || repo.linked {
		t.Fatalf("callback: %+v, %v, linked %v", res, err, repo.linked)
	}
	if tok, err := s.Exchange(context.Background(), res.AppCode, "verifier"); err != nil || tok != "" || !repo.linked {
		t.Fatalf("exchange: %q, %v, linked %v", tok, err, repo.linked)
	}
}

type signupRepo struct {
	fakeRepo
	name string
}

func (*signupRepo) UserByEmail(context.Context, string) (string, bool, error) {
	return "", false, core.ErrNotFound
}
func (f *signupRepo) CreateUser(_ context.Context, _, _, name, _ string) (string, bool, error) {
	f.name = name
	return "u1", true, nil
}

// Apple's ID token has no name; the one it posts must reach the new account.
func TestSignupUsesPostedName(t *testing.T) {
	repo := &signupRepo{}
	s := &Service{Repo: repo, Sessions: fakeSessions{}, Providers: map[string]Provider{"apple": fakeProvider{}}}
	if _, err := s.Callback(context.Background(), "apple", Callback{Code: "c", Name: "Åse Holm"}); err != nil || repo.name != "Åse Holm" {
		t.Fatalf("name %q, err %v", repo.name, err)
	}
}
