package gdpr

import (
	"context"
	"errors"
	"testing"

	"zencial/internal/media"
)

type fakeRepo struct {
	Repository
	deleted bool
}

func (*fakeRepo) Account(context.Context, string) (string, bool, error) { return "anna", false, nil }
func (*fakeRepo) BlobKeys(context.Context, string) ([]string, error)    { return []string{"k"}, nil }
func (f *fakeRepo) DeleteUser(context.Context, string) error            { f.deleted = true; return nil }

type fakeBlobs struct {
	media.Blobs
	err error
}

func (f fakeBlobs) Delete(context.Context, ...string) error { return f.err }

type fakeBilling struct{ err error }

func (f fakeBilling) Close(context.Context, string) error { return f.err }

// If the membership cannot be ended the account must stay, or its owner keeps paying with no way to stop it.
func TestEraseEndsMembershipFirst(t *testing.T) {
	repo := &fakeRepo{}
	s := &Service{Repo: repo, Blobs: fakeBlobs{}, Billing: fakeBilling{errors.New("stripe down")}}
	if err := s.Erase(context.Background(), "u", "anna"); err == nil || repo.deleted {
		t.Fatalf("err %v, deleted %v", err, repo.deleted)
	}
}

// If the files can't be deleted the account must stay, or nothing knows which files are left.
func TestEraseDeletesFilesFirst(t *testing.T) {
	repo := &fakeRepo{}
	if err := (&Service{Repo: repo, Blobs: fakeBlobs{err: errors.New("down")}}).Erase(context.Background(), "u", "anna"); err == nil || repo.deleted {
		t.Fatalf("err %v, deleted %v", err, repo.deleted)
	}
	if err := (&Service{Repo: repo, Blobs: fakeBlobs{}}).Erase(context.Background(), "u", "anna"); err != nil || !repo.deleted {
		t.Fatalf("err %v, deleted %v", err, repo.deleted)
	}
}
