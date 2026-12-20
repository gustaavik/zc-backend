// Package posts covers posts, comments, reactions, shares and the feed.
package posts

import (
	"context"
	"strings"

	"zencial/internal/httpx"
)

type NewPost struct {
	AuthorID     string   `json:"-"`
	TargetType   string   `json:"target_type"`
	TargetID     string   `json:"target_id"`
	Body         string   `json:"body"`
	MediaIDs     []string `json:"media_ids"`
	SharedPostID *string  `json:"shared_post_id"`
}

// Meta is what the rules need to know about an existing post.
type Meta struct {
	AuthorID, TargetType, TargetID string
	SharedPostID                   *string
	Visible, InPrivateCommunity    bool
}

type Store interface {
	Feed(ctx context.Context, viewer string, top bool, before *string, offset, limit int) ([]byte, error)
	ByTarget(ctx context.Context, viewer, ttype, tid string, before *string, limit int) ([]byte, error)
	Get(ctx context.Context, viewer, id string) ([]byte, error)
	Meta(ctx context.Context, viewer, id string) (Meta, error)
	CanPostTo(ctx context.Context, author, ttype, tid string) (bool, error)
	CanModerate(ctx context.Context, user, ttype, tid string) (bool, error)
	OwnsMedia(ctx context.Context, user string, ids []string) (bool, error)
	Create(ctx context.Context, p NewPost) (string, error)
	UpdateBody(ctx context.Context, id, body string) error
	Delete(ctx context.Context, id string) error

	Comments(ctx context.Context, viewer, postID string, after *string, limit int) ([]byte, error)
	Comment(ctx context.Context, viewer, id string) ([]byte, error)
	CreateComment(ctx context.Context, postID, author string, parentID *string, body string) (string, error)
	CommentMeta(ctx context.Context, id string) (postID, authorID string, parentID *string, err error)
	DeleteComment(ctx context.Context, id string) error

	SubjectOwner(ctx context.Context, viewer, stype, id string) (owner, postID string, err error)
	React(ctx context.Context, user, stype, id, kind string) error
	Unreact(ctx context.Context, user, stype, id string) error
}

// Notifier tells users about activity on their content.
type Notifier interface {
	Notify(ctx context.Context, userID, actorID, kind, subjectType, subjectID string)
}

type Service struct {
	Store  Store
	Notify Notifier
}

const maxMedia = 10

func (s *Service) Create(ctx context.Context, p NewPost) (string, error) {
	p.Body = strings.TrimSpace(p.Body)
	if p.Body == "" && len(p.MediaIDs) == 0 && p.SharedPostID == nil {
		return "", httpx.Invalid("post_empty")
	}
	if len(p.MediaIDs) > maxMedia {
		return "", httpx.Invalid("too_many_media")
	}
	if p.TargetType == "profile" && p.TargetID == "" {
		p.TargetID = p.AuthorID
	}
	ok, err := s.Store.CanPostTo(ctx, p.AuthorID, p.TargetType, p.TargetID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", httpx.ErrForbidden
	}
	if len(p.MediaIDs) > 0 {
		if ok, err := s.Store.OwnsMedia(ctx, p.AuthorID, p.MediaIDs); err != nil || !ok {
			return "", firstErr(err, httpx.Invalid("media_invalid"))
		}
	}
	var sharedAuthor string
	if p.SharedPostID != nil {
		m, err := s.Store.Meta(ctx, p.AuthorID, *p.SharedPostID)
		if err != nil {
			return "", err
		}
		if !m.Visible || m.InPrivateCommunity {
			return "", httpx.ErrForbidden
		}
		if m.SharedPostID != nil { // share the original, not the share
			p.SharedPostID = m.SharedPostID
			if m, err = s.Store.Meta(ctx, p.AuthorID, *p.SharedPostID); err != nil {
				return "", err
			}
		}
		sharedAuthor = m.AuthorID
	}
	id, err := s.Store.Create(ctx, p)
	if err != nil {
		return "", err
	}
	if sharedAuthor != "" && sharedAuthor != p.AuthorID {
		s.Notify.Notify(ctx, sharedAuthor, p.AuthorID, "share", "post", *p.SharedPostID)
	}
	return id, nil
}

// visible loads a post's meta and hides posts the viewer may not see.
func (s *Service) visible(ctx context.Context, viewer, id string) (Meta, error) {
	m, err := s.Store.Meta(ctx, viewer, id)
	if err != nil {
		return m, err
	}
	if !m.Visible {
		return m, httpx.ErrNotFound
	}
	return m, nil
}

func (s *Service) Get(ctx context.Context, viewer, id string) ([]byte, error) {
	if _, err := s.visible(ctx, viewer, id); err != nil {
		return nil, err
	}
	return s.Store.Get(ctx, viewer, id)
}

func (s *Service) Edit(ctx context.Context, user, id, body string) error {
	m, err := s.visible(ctx, user, id)
	if err != nil {
		return err
	}
	if m.AuthorID != user {
		return httpx.ErrForbidden
	}
	return s.Store.UpdateBody(ctx, id, strings.TrimSpace(body))
}

// Delete is allowed for the author, the target's moderators and admins.
func (s *Service) Delete(ctx context.Context, user, id string) error {
	m, err := s.visible(ctx, user, id)
	if err != nil {
		return err
	}
	if m.AuthorID != user {
		ok, err := s.Store.CanModerate(ctx, user, m.TargetType, m.TargetID)
		if err != nil {
			return err
		}
		if !ok {
			return httpx.ErrForbidden
		}
	}
	return s.Store.Delete(ctx, id)
}

func (s *Service) ByTarget(ctx context.Context, viewer, ttype, tid string, before *string, limit int) ([]byte, error) {
	switch ttype {
	case "profile", "community", "event":
	default:
		return nil, httpx.Invalid("target_invalid")
	}
	return s.Store.ByTarget(ctx, viewer, ttype, tid, before, limit)
}

func (s *Service) Comments(ctx context.Context, viewer, postID string, after *string, limit int) ([]byte, error) {
	if _, err := s.visible(ctx, viewer, postID); err != nil {
		return nil, err
	}
	return s.Store.Comments(ctx, viewer, postID, after, limit)
}

func (s *Service) AddComment(ctx context.Context, user, postID string, parentID *string, body string) ([]byte, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, httpx.Invalid("comment_empty")
	}
	m, err := s.visible(ctx, user, postID)
	if err != nil {
		return nil, err
	}
	var parentAuthor string
	if parentID != nil {
		pPost, pAuthor, pParent, err := s.Store.CommentMeta(ctx, *parentID)
		if err != nil {
			return nil, err
		}
		if pPost != postID {
			return nil, httpx.Invalid("parent_invalid")
		}
		if pParent != nil { // keep threads one level deep
			parentID = pParent
		}
		parentAuthor = pAuthor
	}
	id, err := s.Store.CreateComment(ctx, postID, user, parentID, body)
	if err != nil {
		return nil, err
	}
	if m.AuthorID != user {
		s.Notify.Notify(ctx, m.AuthorID, user, "comment", "post", postID)
	}
	if parentAuthor != "" && parentAuthor != user && parentAuthor != m.AuthorID {
		s.Notify.Notify(ctx, parentAuthor, user, "reply", "post", postID)
	}
	return s.Store.Comment(ctx, user, id)
}

func (s *Service) DeleteComment(ctx context.Context, user, id string) error {
	postID, author, _, err := s.Store.CommentMeta(ctx, id)
	if err != nil {
		return err
	}
	if author != user {
		m, err := s.visible(ctx, user, postID)
		if err != nil {
			return err
		}
		// Post authors may remove comments on their posts, as may moderators.
		ok := m.AuthorID == user
		if !ok {
			if ok, err = s.Store.CanModerate(ctx, user, m.TargetType, m.TargetID); err != nil {
				return err
			}
		}
		if !ok {
			return httpx.ErrForbidden
		}
	}
	return s.Store.DeleteComment(ctx, id)
}

var reactionKinds = map[string]bool{"like": true, "love": true, "haha": true, "wow": true, "sad": true, "angry": true}

func (s *Service) React(ctx context.Context, user, stype, id, kind string) error {
	if !reactionKinds[kind] || (stype != "post" && stype != "comment") {
		return httpx.Invalid("reaction_invalid")
	}
	owner, postID, err := s.Store.SubjectOwner(ctx, user, stype, id)
	if err != nil {
		return err
	}
	if _, err := s.visible(ctx, user, postID); err != nil {
		return err
	}
	if err := s.Store.React(ctx, user, stype, id, kind); err != nil {
		return err
	}
	if owner != user {
		s.Notify.Notify(ctx, owner, user, "reaction", "post", postID)
	}
	return nil
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
