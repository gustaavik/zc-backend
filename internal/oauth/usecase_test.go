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
	codes map[string][2]string
}

func (f *appRepo) TakeState(context.Context, string, string) (State, error) {
	sum := sha256.Sum256([]byte("verifier"))
	return State{AppChallenge: base64.RawURLEncoding.EncodeToString(sum[:])}, nil
}
func (f *appRepo) SaveAppCode(_ context.Context, code, session, challenge string, _ time.Time) error {
	f.codes[code] = [2]string{session, challenge}
	return nil
}
func (f *appRepo) TakeAppCode(_ context.Context, code string) (string, string, error) {
	c, ok := f.codes[code]
	if !ok {
		return "", "", core.ErrNotFound
	}
	delete(f.codes, code)
	return c[0], c[1], nil
}

// The app gets a one-time code, never the session in the redirect, and only the right verifier redeems it.
func TestAppCodeNeedsVerifier(t *testing.T) {
	repo := &appRepo{codes: map[string][2]string{}}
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
