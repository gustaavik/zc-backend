package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"zencial/internal/core"
)

type verifyRepo struct {
	Repository
	tokens   map[string]bool // token hash -> unused
	verified bool
}

func (r *verifyRepo) CreateVerification(_ context.Context, h []byte, _ string, _ time.Time) error {
	r.tokens[string(h)] = true
	return nil
}
func (r *verifyRepo) ConsumeVerification(_ context.Context, h []byte) error {
	if !r.tokens[string(h)] {
		return core.ErrNotFound
	}
	delete(r.tokens, string(h))
	r.verified = true
	return nil
}
func (r *verifyRepo) EmailStatus(context.Context, string) (string, bool, error) {
	return "a@example.dk", r.verified, nil
}

type mailLog []string

func (m *mailLog) Send(to, _, body string) error { *m = append(*m, body); return nil }

func TestEmailVerification(t *testing.T) {
	repo := &verifyRepo{tokens: map[string]bool{}}
	var sent mailLog
	s := &Service{Repo: repo, Mail: &sent, BaseURL: "https://zencial.net"}
	ctx := context.Background()

	if err := s.ResendVerification(ctx, "u"); err != nil || len(sent) != 1 {
		t.Fatalf("resend: err %v, %d mails", err, len(sent))
	}
	_, token, ok := strings.Cut(strings.TrimSpace(sent[0]), "/verify?token=")
	if !ok {
		t.Fatalf("no link in %q", sent[0])
	}
	if err := s.VerifyEmail(ctx, "wrong"); err == nil {
		t.Error("unknown token accepted")
	}
	if err := s.VerifyEmail(ctx, token); err != nil || !repo.verified {
		t.Fatalf("verify: %v", err)
	}
	if err := s.VerifyEmail(ctx, token); err == nil {
		t.Error("token reused")
	}
	if err := s.ResendVerification(ctx, "u"); err != nil || len(sent) != 1 {
		t.Errorf("mailed an already confirmed address")
	}
}

func TestSignupNeedsTerms(t *testing.T) {
	s := &Service{}
	_, err := s.Signup(context.Background(), Signup{Email: "a@example.dk", Password: "longenough1", Handle: "anna", DisplayName: "Anna"})
	if e, ok := err.(*core.Error); !ok || e.Code != "terms_required" {
		t.Fatalf("want terms_required, got %v", err)
	}
}

func TestSignupNeedsInvite(t *testing.T) {
	s := &Service{InviteOnly: true}
	_, err := s.Signup(context.Background(), Signup{Email: "a@example.dk", Password: "longenough1", Handle: "anna", DisplayName: "Anna",
		AcceptTerms: true, Invite: " - "})
	if e, ok := err.(*core.Error); !ok || e.Code != "invite_required" {
		t.Fatalf("want invite_required, got %v", err)
	}
}

type resetRepo struct{ Repository }

func (resetRepo) UserByEmail(context.Context, string) (string, string, error)  { return "u", "", nil }
func (resetRepo) CreateReset(context.Context, []byte, string, time.Time) error { return nil }

type slowMail struct{ release, sent chan struct{} }

func (m slowMail) Send(string, string, string) error { <-m.release; close(m.sent); return nil }

// Waiting for the mail server would show that the account exists.
func TestResetDoesNotWaitForTheMail(t *testing.T) {
	m := slowMail{make(chan struct{}), make(chan struct{})}
	s := &Service{Repo: resetRepo{}, Mail: m}
	if err := s.RequestReset(context.Background(), "a@example.dk"); err != nil { // hangs here if it waits
		t.Fatal(err)
	}
	close(m.release)
	select {
	case <-m.sent:
	case <-time.After(5 * time.Second):
		t.Fatal("no mail sent")
	}
}
