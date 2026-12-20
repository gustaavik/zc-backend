package messages

import (
	"context"
	"slices"
	"strings"

	"zencial/internal/core"
)

type Service struct {
	Repo Repository
	Live Live
	Push Pusher // may be nil
}

const maxMembers = 20

func (s *Service) List(ctx context.Context, viewer string) ([]Conversation, error) {
	return s.Repo.List(ctx, viewer)
}

func (s *Service) Get(ctx context.Context, viewer, id string) (Conversation, error) {
	return s.Repo.Get(ctx, viewer, id)
}

// Open returns the existing conversation with exactly these people (plus me), or starts one.
func (s *Service) Open(ctx context.Context, me string, others []string) (Conversation, error) {
	ids := append(slices.DeleteFunc(slices.Clone(others), func(id string) bool { return id == me }), me)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) < 2 || len(ids) > maxMembers {
		return Conversation{}, core.Invalid("members_invalid")
	}
	id, err := s.Repo.Open(ctx, ids)
	if err != nil {
		return Conversation{}, err
	}
	return s.Repo.Get(ctx, me, id)
}

func (s *Service) member(ctx context.Context, convID, user string) error {
	ok, err := s.Repo.IsMember(ctx, convID, user)
	if err != nil {
		return err
	}
	if !ok {
		return core.ErrNotFound
	}
	return nil
}

func (s *Service) Messages(ctx context.Context, user, convID string, p core.Page) ([]Message, error) {
	if err := s.member(ctx, convID, user); err != nil {
		return nil, err
	}
	return s.Repo.Messages(ctx, convID, p)
}

// Send stores the message and delivers it live to every member's tabs, and by push to the others.
func (s *Service) Send(ctx context.Context, sender, convID, body string, mediaID *string) (Message, error) {
	if err := s.member(ctx, convID, sender); err != nil {
		return Message{}, err
	}
	body = strings.TrimSpace(body)
	if body == "" && mediaID == nil {
		return Message{}, core.Invalid("message_empty")
	}
	id, err := s.Repo.Send(ctx, convID, sender, body, mediaID)
	if err != nil {
		return Message{}, err
	}
	m, err := s.Repo.Message(ctx, id)
	if err != nil {
		return Message{}, err
	}
	members, _ := s.Repo.MemberIDs(ctx, convID)
	name, _ := s.Repo.DisplayName(ctx, sender)
	for _, u := range members {
		s.Live.Message(u, m)
		if u != sender && s.Push != nil {
			go s.Push.Push(context.WithoutCancel(ctx), u, "message", name, "/messages/"+convID)
		}
	}
	return m, nil
}

func (s *Service) MarkRead(ctx context.Context, user, convID string) error {
	return s.Repo.MarkRead(ctx, convID, user)
}
