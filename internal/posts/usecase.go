package posts

import (
	"context"
	"strings"

	"zencial/internal/core"
)

type Service struct {
	Repo   Repository
	Notify core.Notifier
}

const maxMedia = 10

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
	if len(p.MediaIDs) > 0 {
		if ok, err := s.Repo.OwnsMedia(ctx, p.AuthorID, p.MediaIDs); err != nil {
			return Post{}, err
		} else if !ok {
			return Post{}, core.Invalid("media_invalid")
		}
	}
	var sharedAuthor string
	if p.SharedPostID != nil {
		m, err := s.Repo.Meta(ctx, p.AuthorID, *p.SharedPostID)
		if err != nil {
			return Post{}, err
		}
		if !m.Visible || m.InPrivateCommunity {
			return Post{}, core.ErrForbidden
		}
		if m.SharedPostID != nil { // share the original, not the share
			p.SharedPostID = m.SharedPostID
			if m, err = s.Repo.Meta(ctx, p.AuthorID, *p.SharedPostID); err != nil {
				return Post{}, err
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
	return s.Repo.Get(ctx, p.AuthorID, id)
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

func (s *Service) Edit(ctx context.Context, user, id, body string) (Post, error) {
	m, err := s.visible(ctx, user, id)
	if err != nil {
		return Post{}, err
	}
	if m.AuthorID != user {
		return Post{}, core.ErrForbidden
	}
	if err := s.Repo.UpdateBody(ctx, id, strings.TrimSpace(body)); err != nil {
		return Post{}, err
	}
	return s.Repo.Get(ctx, user, id)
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
	return s.Repo.Comment(ctx, user, id)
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
