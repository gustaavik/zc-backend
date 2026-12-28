package gdpr

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zencial/internal/media"
)

type fakeRepo struct {
	Repository
	account         Account
	marked, deleted bool
}

func (f *fakeRepo) Account(context.Context, string) (Account, error)   { return f.account, nil }
func (*fakeRepo) IsAdmin(_ context.Context, user string) (bool, error) { return user == "admin", nil }
func (*fakeRepo) BlobKeys(context.Context, string) ([]string, error)   { return []string{"k"}, nil }
func (f *fakeRepo) RequestDeletion(context.Context, string) error      { f.marked = true; return nil }
func (f *fakeRepo) DeleteUser(context.Context, string) error           { f.deleted = true; return nil }

type fakeBlobs struct {
	media.Blobs
	err error
}

func (f fakeBlobs) Delete(context.Context, ...string) error { return f.err }

type fakeBilling struct{ err error }

func (f fakeBilling) Close(context.Context, string) error { return f.err }

type mails chan string

func (m mails) Send(to, _, body string) error { m <- to + "\n" + body; return nil }

// Asking for deletion only marks the account, cuts live connections and tells the owner how to undo it or speed it up.
func TestEraseWaits(t *testing.T) {
	repo, sent, cut := &fakeRepo{account: Account{Handle: "anna", Email: "a@x.dk", Locale: "en"}}, make(mails, 1), ""
	s := &Service{Repo: repo, Mail: sent, Contact: "legal@x.dk", Disconnect: func(u string) { cut = u }}
	if err := s.Erase(context.Background(), "u", "bo"); err == nil || repo.marked {
		t.Fatalf("wrong handle: err %v, marked %v", err, repo.marked)
	}
	if err := s.Erase(context.Background(), "u", "anna"); err != nil || !repo.marked || repo.deleted || cut != "u" {
		t.Fatalf("err %v, %+v, cut %q", err, repo, cut)
	}
	day := time.Now().Add(Grace).Format("2 January 2006")
	if m := <-sent; !strings.HasPrefix(m, "a@x.dk") || !strings.Contains(m, "legal@x.dk") || !strings.Contains(m, day) {
		t.Fatalf("mail = %q", m)
	}
}

func TestEraseRefusesOpenOrders(t *testing.T) {
	repo := &fakeRepo{account: Account{Handle: "anna", OpenOrders: true}}
	if err := (&Service{Repo: repo}).Erase(context.Background(), "u", "anna"); err == nil || repo.marked {
		t.Fatalf("err %v, marked %v", err, repo.marked)
	}
}

// If the membership cannot be ended the account must stay, or its owner keeps paying with no way to stop it.
func TestEraseEndsMembershipFirst(t *testing.T) {
	repo := &fakeRepo{account: Account{Handle: "anna"}}
	s := &Service{Repo: repo, Billing: fakeBilling{errors.New("stripe down")}}
	if err := s.Erase(context.Background(), "u", "anna"); err == nil || repo.marked {
		t.Fatalf("err %v, marked %v", err, repo.marked)
	}
}

func TestEraseNow(t *testing.T) {
	waiting := Account{Handle: "anna", Waiting: true}
	for name, c := range map[string]struct {
		by, handle string
		account    Account
		blobs      error
		ok         bool
	}{
		"admin":        {"admin", "anna", waiting, nil, true},
		"not an admin": {"u", "anna", waiting, nil, false},
		"wrong handle": {"admin", "bo", waiting, nil, false},
		"not waiting":  {"admin", "anna", Account{Handle: "anna"}, nil, false},
		"open order":   {"admin", "anna", Account{Handle: "anna", Waiting: true, OpenOrders: true}, nil, false},
		// the account must stay, or nothing knows which files are left
		"files stay": {"admin", "anna", waiting, errors.New("down"), false},
	} {
		repo := &fakeRepo{account: c.account}
		err := (&Service{Repo: repo, Blobs: fakeBlobs{err: c.blobs}}).EraseNow(context.Background(), c.by, "u", c.handle)
		if (err == nil) != c.ok || repo.deleted != c.ok {
			t.Errorf("%s: err %v, deleted %v", name, err, repo.deleted)
		}
	}
}
