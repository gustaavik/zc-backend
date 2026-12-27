package posts

import (
	"context"
	"errors"
	"slices"
	"testing"

	"zencial/internal/core"
)

// fake embeds Repository so only the methods the rules touch need bodies.
type fake struct {
	Repository
	metas    map[string]Meta
	comments map[string]CommentMeta
	created  NewPost
	post     Post
	parent   *string
	notified []string
}

func (f *fake) Meta(_ context.Context, viewer, id string) (Meta, error) {
	m, ok := f.metas[id]
	if viewer == "hidden" {
		m.Visible = false
	}
	if !ok {
		return m, core.ErrNotFound
	}
	return m, nil
}
func (f *fake) CanPostTo(context.Context, string, string, string) (bool, error) { return true, nil }
func (f *fake) Create(_ context.Context, p NewPost) (string, error)             { f.created = p; return "new", nil }
func (f *fake) Get(context.Context, string, string) (Post, error)               { return f.post, nil }
func (f *fake) Update(context.Context, string, string, []string) error          { return nil }
func (f *fake) CommentMeta(_ context.Context, id string) (CommentMeta, error) {
	return f.comments[id], nil
}
func (f *fake) CreateComment(_ context.Context, _, _ string, parent *string, _ string) (string, error) {
	f.parent = parent
	return "c", nil
}
func (f *fake) FriendsByHandle(_ context.Context, _ string, hs []string) ([]string, error) {
	friends := map[string]string{"anna": "anna", "eve": "eve", "dan": "dan", "hidden": "hidden"} // handle = id here
	var ids []string
	for _, h := range hs {
		if id, ok := friends[h]; ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
func (f *fake) Comment(context.Context, string, string) (Comment, error) { return Comment{}, nil }
func (f *fake) Notify(_ context.Context, user, _, kind, _, _ string) {
	f.notified = append(f.notified, user+":"+kind)
}

func newSvc() (*Service, *fake) {
	f := &fake{metas: map[string]Meta{
		"pub":      {AuthorID: "anna", Visible: true},
		"private":  {AuthorID: "anna", Visible: true, Restricted: true},
		"share":    {AuthorID: "bo", Visible: true, SharedPostID: ptr("pub")},
		"oldshare": {AuthorID: "bo", Visible: true, SharedPostID: ptr("private")},
	}, comments: map[string]CommentMeta{"top": {PostID: "pub", AuthorID: "bo"}, "reply": {PostID: "pub", AuthorID: "cy", ParentID: ptr("top")}}}
	return &Service{Repo: f, Notify: f, Tracks: tracks{}}, f
}

type tracks struct{}

func (tracks) Track(_ context.Context, id string) (core.Track, error) {
	if id != "42" {
		return core.Track{}, core.ErrNotFound
	}
	return core.Track{ID: "42", Title: "Song", Artist: "Band"}, nil
}

func TestCreateWithMusic(t *testing.T) {
	s, f := newSvc()
	ctx := context.Background()
	if _, err := s.Create(ctx, NewPost{AuthorID: "bo", TargetType: "profile", MusicID: ptr("42")}); err == nil {
		t.Fatal("music alone accepted as a post")
	}
	if _, err := s.Create(ctx, NewPost{AuthorID: "bo", TargetType: "profile", Body: "hej", MusicID: ptr("7")}); err == nil {
		t.Fatal("unknown track accepted")
	}
	if _, err := s.Create(ctx, NewPost{AuthorID: "bo", TargetType: "profile", Body: "hej", MusicID: ptr("42")}); err != nil {
		t.Fatal(err)
	}
	if m := f.created.Music; m == nil || m.Title != "Song" {
		t.Fatalf("track not looked up: %+v", m)
	}
	for _, start := range []int{-1, 16} {
		if _, err := s.Create(ctx, NewPost{AuthorID: "bo", TargetType: "profile", Body: "hej", MusicID: ptr("42"), MusicStart: start}); err == nil {
			t.Fatalf("clip start %d accepted", start)
		}
	}
	if _, err := s.Create(ctx, NewPost{AuthorID: "bo", TargetType: "profile", Body: "hej", MusicID: ptr("42"), MusicStart: 15}); err != nil {
		t.Fatal(err)
	}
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
	if _, err := s.Create(context.Background(), NewPost{AuthorID: "bo", TargetType: "profile", SharedPostID: ptr("oldshare")}); !errors.Is(err, core.ErrForbidden) {
		t.Fatalf("sharing a share of a post made private since: got %v", err)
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

func TestMentions(t *testing.T) {
	if got := mentions("hi @Eve and @eve, mail x@anna.dk @ab @dan!"); len(got) != 2 || got[0] != "eve" || got[1] != "dan" {
		t.Fatalf("mentions: %v", got)
	}
	s, f := newSvc()
	// anna is the post author (already told), dan is the commenter, zed isn't a friend, hidden can't see the post
	if _, err := s.AddComment(context.Background(), "dan", "pub", nil, "@anna @eve @dan @zed @hidden"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"anna:comment", "eve:mention"}; !slices.Equal(f.notified, want) {
		t.Fatalf("notifications: got %v, want %v", f.notified, want)
	}
}

func TestEditCannotEmptyAPost(t *testing.T) {
	s, f := newSvc()
	if _, err := s.Edit(context.Background(), "anna", "pub", "  ", nil); err == nil {
		t.Error("post left empty")
	}
	f.post.Media = []core.MediaRef{{ID: "m"}}
	if _, err := s.Edit(context.Background(), "anna", "pub", "", nil); err != nil {
		t.Errorf("photo without text: %v", err)
	}
	f.post.Poll = &Poll{}
	if _, err := s.Edit(context.Background(), "anna", "pub", "", nil); err == nil {
		t.Error("emptied a poll's question")
	}
}

func TestEditOnlyReordersMedia(t *testing.T) {
	s, f := newSvc()
	f.post.Media = []core.MediaRef{{ID: "a"}, {ID: "b"}}
	for _, c := range []struct {
		ids []string
		ok  bool
	}{
		{nil, true}, {[]string{"b", "a"}, true},
		{[]string{}, false}, {[]string{"a"}, false}, {[]string{"a", "a"}, false}, {[]string{"a", "x"}, false}, {[]string{"a", "b", "x"}, false},
	} {
		if _, err := s.Edit(context.Background(), "anna", "pub", "hej", c.ids); (err == nil) != c.ok {
			t.Errorf("%v: %v", c.ids, err)
		}
	}
}

func TestPollValid(t *testing.T) {
	long := string(make([]rune, 101))
	for _, c := range []struct {
		options []string
		days    int
		want    bool
	}{
		{[]string{"A", "B"}, 7, true},
		{[]string{"1", "2", "3", "4", "5", "6"}, 30, true},
		{[]string{"A"}, 7, false},
		{[]string{"1", "2", "3", "4", "5", "6", "7"}, 7, false},
		{[]string{"A", " "}, 7, false},
		{[]string{"Ja", " ja"}, 7, false},
		{[]string{"A", "x" + long}, 7, false},
		{[]string{"A", "B"}, 0, false},
		{[]string{"A", "B"}, 31, false},
	} {
		if got := (&NewPoll{Options: c.options, Days: c.days}).valid(); got != c.want {
			t.Errorf("%q for %d days: %v", c.options, c.days, got)
		}
	}
}
