package posts

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"zencial/internal/core"
)

type Service struct {
	Repo   Repository
	Notify core.Notifier
	Tracks Tracks
}

const maxMedia = 10

// A post plays a 15-second clip of the catalogue's 30-second preview, starting at most maxMusicStart in.
const maxMusicStart = 15

// mentionRe matches @handle; handles are [A-Za-z0-9_]{3,30} (users table check).
var mentionRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_@])@([A-Za-z0-9_]{3,30})\b`)

const maxMentions = 10

// mentions returns the distinct handles tagged in body, lowercased, at most maxMentions.
func mentions(body string) []string {
	var hs []string
	seen := map[string]bool{}
	for _, m := range mentionRe.FindAllStringSubmatch(body, -1) {
		h := strings.ToLower(m[1])
		if !seen[h] && len(hs) < maxMentions {
			seen[h] = true
			hs = append(hs, h)
		}
	}
	return hs
}

func (s *Service) Feed(ctx context.Context, viewer string, q FeedQuery) ([]Post, error) {
	q.Offset = max(q.Offset, 0)
	return s.Repo.Feed(ctx, viewer, q)
}

func (s *Service) Create(ctx context.Context, p NewPost) (Post, error) {
	p.Body = strings.TrimSpace(p.Body)
	if p.Body == "" && len(p.MediaIDs) == 0 && p.SharedPostID == nil {
		return Post{}, core.Invalid("post_empty")
	}
	if len(p.MediaIDs) > maxMedia {
		return Post{}, core.Invalid("too_many_media")
	}
	if p.TargetType == "profile" && p.TargetID == "" {
		p.TargetID = p.AuthorID
	}
	ok, err := s.Repo.CanPostTo(ctx, p.AuthorID, p.TargetType, p.TargetID)
	if err != nil {
		return Post{}, err
	}
	if !ok {
		return Post{}, core.ErrForbidden
	}
	if p.Poll != nil && (p.Body == "" || !p.Poll.valid()) {
		return Post{}, core.Invalid("poll_invalid")
	}
	if len(p.MediaIDs) > 0 {
		if ok, err := s.Repo.OwnsMedia(ctx, p.AuthorID, p.MediaIDs); err != nil {
			return Post{}, err
		} else if !ok {
			return Post{}, core.Invalid("media_invalid")
		}
	}
	if p.MusicStart < 0 || p.MusicStart > maxMusicStart || (p.MusicStart > 0 && p.MusicID == nil) {
		return Post{}, core.Invalid("music_start_invalid")
	}
	if p.MusicID != nil {
		t, err := s.Tracks.Track(ctx, *p.MusicID)
		if errors.Is(err, core.ErrNotFound) {
			return Post{}, core.Invalid("music_invalid")
		} else if err != nil {
			return Post{}, err
		}
		p.Music = &t // stored as given by the catalogue, not the client
	}
	var sharedAuthor string
	if p.SharedPostID != nil {
		m, err := s.Repo.Meta(ctx, p.AuthorID, *p.SharedPostID)
		if err != nil {
			return Post{}, err
		}
		if !m.Visible || m.Restricted {
			return Post{}, core.ErrForbidden
		}
		if m.SharedPostID != nil { // share the original, not the share
			p.SharedPostID = m.SharedPostID
			if m, err = s.Repo.Meta(ctx, p.AuthorID, *p.SharedPostID); err != nil {
				return Post{}, err
			}
			if !m.Visible || m.Restricted { // it may have been made private since it was shared
				return Post{}, core.ErrForbidden
			}
		}
		sharedAuthor = m.AuthorID
	}
	id, err := s.Repo.Create(ctx, p)
	if err != nil {
		return Post{}, err
	}
	if sharedAuthor != "" && sharedAuthor != p.AuthorID {
		s.Notify.Notify(ctx, sharedAuthor, p.AuthorID, "share", "post", *p.SharedPostID)
	}
	if p.Poll != nil {
		go s.notifyPoll(context.WithoutCancel(ctx), p, id) // the author needn't wait for it
	}
	return s.Repo.Get(ctx, p.AuthorID, id)
}

// notifyPoll tells the community's other members about a new poll, if it's one to announce. The poll is already saved, so a failure is logged.
// shortcut: one insert and push per member, move to a batch insert and a push queue at a few thousand members.
func (s *Service) notifyPoll(ctx context.Context, p NewPost, postID string) {
	if ok, err := s.Repo.AnnouncesPoll(ctx, p.AuthorID, p.TargetType, p.TargetID); err != nil {
		slog.Error("poll announcement", "err", err)
		return
	} else if !ok {
		return
	}
	ids, err := s.Repo.CommunityMembers(ctx, p.TargetID)
	if err != nil {
		slog.Error("poll members", "err", err)
		return
	}
	for _, id := range ids {
		if id != p.AuthorID {
			s.Notify.Notify(ctx, id, p.AuthorID, "poll", "post", postID)
		}
	}
}

// RunPollNotices sends the reminders to vote and the results that are due.
func (s *Service) RunPollNotices(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		due, err := s.Repo.PollNotices(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("poll notices failed", "err", err)
		}
		for _, r := range due {
			s.Notify.Notify(ctx, r.UserID, r.AuthorID, r.Kind, "post", r.PostID)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// valid trims the options and checks there are 2-6 different ones, running for at most 30 days.
func (p *NewPoll) valid() bool {
	seen := map[string]bool{}
	for i, o := range p.Options {
		o = strings.TrimSpace(o)
		if o == "" || utf8.RuneCountInString(o) > 100 || seen[strings.ToLower(o)] {
			return false
		}
		seen[strings.ToLower(o)], p.Options[i] = true, o
	}
	return len(p.Options) >= 2 && len(p.Options) <= 6 && p.Days >= 1 && p.Days <= 30
}

// Vote casts or changes the user's vote while the poll runs.
func (s *Service) Vote(ctx context.Context, user, id string, choice int) (Post, error) {
	p, err := s.Get(ctx, user, id)
	if err != nil {
		return Post{}, err
	}
	if p.Poll == nil {
		return Post{}, core.ErrNotFound
	}
	if choice < 0 || choice >= len(p.Poll.Options) {
		return Post{}, core.Invalid("poll_choice_invalid")
	}
	if open, err := s.Repo.Vote(ctx, user, id, choice); err != nil {
		return Post{}, err
	} else if !open {
		return Post{}, core.Conflict("poll_closed")
	}
	return s.Repo.Get(ctx, user, id)
}

// visible loads a post's meta and hides posts the viewer may not see.
func (s *Service) visible(ctx context.Context, viewer, id string) (Meta, error) {
	m, err := s.Repo.Meta(ctx, viewer, id)
	if err != nil {
		return m, err
	}
	if !m.Visible {
		return m, core.ErrNotFound
	}
	return m, nil
}

func (s *Service) Get(ctx context.Context, viewer, id string) (Post, error) {
	if _, err := s.visible(ctx, viewer, id); err != nil {
		return Post{}, err
	}
	return s.Repo.Get(ctx, viewer, id)
}

// Edit changes the text and, unless mediaIDs is nil, the order of the media: the same files, none added or left out.
func (s *Service) Edit(ctx context.Context, user, id, body string, mediaIDs []string) (Post, error) {
	m, err := s.visible(ctx, user, id)
	if err != nil {
		return Post{}, err
	}
	if m.AuthorID != user {
		return Post{}, core.ErrForbidden
	}
	body = strings.TrimSpace(body)
	p, err := s.Repo.Get(ctx, user, id)
	if err != nil {
		return Post{}, err
	}
	if mediaIDs != nil && !sameMedia(p.Media, mediaIDs) {
		return Post{}, core.Invalid("media_invalid")
	}
	if body == "" { // fine only when something else is left to show
		if p.Poll != nil { // the body is its question
			return Post{}, core.Invalid("poll_invalid")
		}
		if len(p.Media) == 0 && p.Shared == nil && p.Listing == nil {
			return Post{}, core.Invalid("post_empty")
		}
	}
	if err := s.Repo.Update(ctx, id, body, mediaIDs); err != nil {
		return Post{}, err
	}
	return s.Repo.Get(ctx, user, id)
}

// sameMedia is true when ids are exactly the media, in any order.
func sameMedia(media []core.MediaRef, ids []string) bool {
	have := make([]string, len(media))
	for i, m := range media {
		have[i] = m.ID
	}
	slices.Sort(have)
	return slices.Equal(have, slices.Sorted(slices.Values(ids)))
}

// Delete is allowed for the author, the target's moderators and admins.
func (s *Service) Delete(ctx context.Context, user, id string) error {
	m, err := s.visible(ctx, user, id)
	if err != nil {
		return err
	}
	if m.AuthorID != user {
		if err := s.mustModerate(ctx, user, m); err != nil {
			return err
		}
	}
	return s.Repo.Delete(ctx, id)
}

func (s *Service) mustModerate(ctx context.Context, user string, m Meta) error {
	ok, err := s.Repo.CanModerate(ctx, user, m.TargetType, m.TargetID)
	if err != nil {
		return err
	}
	if !ok {
		return core.ErrForbidden
	}
	return nil
}

func (s *Service) ByTarget(ctx context.Context, viewer, ttype, tid string, p core.Page) ([]Post, error) {
	switch ttype {
	case "profile", "community", "event":
	default:
		return nil, core.Invalid("target_invalid")
	}
	return s.Repo.ByTarget(ctx, viewer, ttype, tid, p)
}

func (s *Service) Comments(ctx context.Context, viewer, postID string, after *string) ([]Comment, error) {
	if _, err := s.visible(ctx, viewer, postID); err != nil {
		return nil, err
	}
	return s.Repo.Comments(ctx, viewer, postID, after, 50)
}

func (s *Service) AddComment(ctx context.Context, user, postID string, parentID *string, body string) (Comment, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return Comment{}, core.Invalid("comment_empty")
	}
	m, err := s.visible(ctx, user, postID)
	if err != nil {
		return Comment{}, err
	}
	var parentAuthor string
	if parentID != nil {
		pm, err := s.Repo.CommentMeta(ctx, *parentID)
		if err != nil {
			return Comment{}, err
		}
		if pm.PostID != postID {
			return Comment{}, core.Invalid("parent_invalid")
		}
		if pm.ParentID != nil { // keep threads one level deep
			parentID = pm.ParentID
		}
		parentAuthor = pm.AuthorID
	}
	id, err := s.Repo.CreateComment(ctx, postID, user, parentID, body)
	if err != nil {
		return Comment{}, err
	}
	if m.AuthorID != user {
		s.Notify.Notify(ctx, m.AuthorID, user, "comment", "post", postID)
	}
	if parentAuthor != "" && parentAuthor != user && parentAuthor != m.AuthorID {
		s.Notify.Notify(ctx, parentAuthor, user, "reply", "post", postID)
	}
	s.notifyMentions(ctx, user, postID, body, m.AuthorID, parentAuthor)
	return s.Repo.Comment(ctx, user, id)
}

// notifyMentions tells the commenter's friends tagged in body, if they can see the post
// and weren't already notified as the post or parent comment author.
// The comment is already saved, so a failure here is logged rather than returned.
func (s *Service) notifyMentions(ctx context.Context, user, postID, body string, skip ...string) {
	hs := mentions(body)
	if len(hs) == 0 {
		return
	}
	ids, err := s.Repo.FriendsByHandle(ctx, user, hs)
	if err != nil {
		slog.Error("mention lookup", "err", err)
		return
	}
	for _, id := range ids {
		if id == user || slices.Contains(skip, id) {
			continue
		}
		if fm, err := s.Repo.Meta(ctx, id, postID); err != nil || !fm.Visible {
			continue
		}
		s.Notify.Notify(ctx, id, user, "mention", "post", postID)
	}
}

// DeleteComment is allowed for the comment's author, the post's author and moderators.
func (s *Service) DeleteComment(ctx context.Context, user, id string) error {
	c, err := s.Repo.CommentMeta(ctx, id)
	if err != nil {
		return err
	}
	if c.AuthorID != user {
		m, err := s.visible(ctx, user, c.PostID)
		if err != nil {
			return err
		}
		if m.AuthorID != user {
			if err := s.mustModerate(ctx, user, m); err != nil {
				return err
			}
		}
	}
	return s.Repo.DeleteComment(ctx, id)
}

var reactionKinds = map[string]bool{"like": true, "love": true, "haha": true, "wow": true, "sad": true, "angry": true}

func (s *Service) React(ctx context.Context, user, stype, id, kind string) error {
	if !reactionKinds[kind] || (stype != "post" && stype != "comment") {
		return core.Invalid("reaction_invalid")
	}
	owner, postID, err := s.Repo.SubjectOwner(ctx, stype, id)
	if err != nil {
		return err
	}
	if _, err := s.visible(ctx, user, postID); err != nil {
		return err
	}
	if err := s.Repo.React(ctx, user, stype, id, kind); err != nil {
		return err
	}
	if owner != user {
		s.Notify.Notify(ctx, owner, user, "reaction", "post", postID)
	}
	return nil
}

func (s *Service) Unreact(ctx context.Context, user, stype, id string) error {
	return s.Repo.Unreact(ctx, user, stype, id)
}
