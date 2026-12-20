package posts

import (
	"context"
	"errors"
	"testing"

	"zencial/internal/core"
)

// fake embeds Repository so only the methods the rules touch need bodies.
type fake struct {
	Repository
	metas    map[string]Meta
	comments map[string]CommentMeta
	created  NewPost
	parent   *string
	notified []string
}

func (f *fake) Meta(_ context.Context, _, id string) (Meta, error) {
	m, ok := f.metas[id]
	if !ok {
		return m, core.ErrNotFound
	}
	return m, nil
}
func (f *fake) CanPostTo(context.Context, string, string, string) (bool, error) { return true, nil }
func (f *fake) Create(_ context.Context, p NewPost) (string, error)             { f.created = p; return "new", nil }
func (f *fake) Get(context.Context, string, string) (Post, error)               { return Post{}, nil }
func (f *fake) CommentMeta(_ context.Context, id string) (CommentMeta, error) {
	return f.comments[id], nil
}
func (f *fake) CreateComment(_ context.Context, _, _ string, parent *string, _ string) (string, error) {
	f.parent = parent
	return "c", nil
}
func (f *fake) Comment(context.Context, string, string) (Comment, error) { return Comment{}, nil }
func (f *fake) Notify(_ context.Context, user, _, kind, _, _ string) {
	f.notified = append(f.notified, user+":"+kind)
}

func newSvc() (*Service, *fake) {
	f := &fake{metas: map[string]Meta{
		"pub":     {AuthorID: "anna", Visible: true},
		"private": {AuthorID: "anna", Visible: true, InPrivateCommunity: true},
		"share":   {AuthorID: "bo", Visible: true, SharedPostID: ptr("pub")},
	}, comments: map[string]CommentMeta{"top": {PostID: "pub", AuthorID: "bo"}, "reply": {PostID: "pub", AuthorID: "cy", ParentID: ptr("top")}}}
	return &Service{Repo: f, Notify: f}, f
}

func ptr(s string) *string { return &s }

func TestCreateRules(t *testing.T) {
	s, f := newSvc()
	if _, err := s.Create(context.Background(), NewPost{AuthorID: "bo", TargetType: "profile"}); err == nil {
		t.Fatal("empty post accepted")
	}
	_, err := s.Create(context.Background(), NewPost{AuthorID: "bo", TargetType: "profile", SharedPostID: ptr("private")})
	if !errors.Is(err, core.ErrForbidden) {
		t.Fatalf("sharing a private community post: got %v", err)
	}
	if _, err := s.Create(context.Background(), NewPost{AuthorID: "cy", TargetType: "profile", SharedPostID: ptr("share")}); err != nil {
		t.Fatal(err)
	}
	if *f.created.SharedPostID != "pub" || f.created.TargetID != "cy" {
		t.Fatalf("share of a share should point at the original on own profile, got %+v", f.created)
	}
	if len(f.notified) != 1 || f.notified[0] != "anna:share" {
		t.Fatalf("original author not notified: %v", f.notified)
	}
}

func TestRepliesStayOneLevel(t *testing.T) {
	s, f := newSvc()
	if _, err := s.AddComment(context.Background(), "dan", "pub", ptr("reply"), "hej"); err != nil {
		t.Fatal(err)
	}
	if f.parent == nil || *f.parent != "top" {
		t.Fatalf("reply to a reply should attach to the top comment, got %v", f.parent)
	}
	// post author + parent comment author both hear about it
	if len(f.notified) != 2 {
		t.Fatalf("notifications: %v", f.notified)
	}
}
