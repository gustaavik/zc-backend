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

// Sizes of the browser's E2E blobs (see frontend/src/lib/e2e.ts); anything else is garbage.
const (
	publicKeyLen  = 1216         // X-Wing public key
	sealedKeyLen  = 12 + 32 + 16 // AES-GCM iv, 32-byte seed, tag
	saltLen       = 16
	wrappedKeyLen = 1120 + 32 + 16 // X-Wing ciphertext, AES-GCM-wrapped 32-byte message key + tag
	maxCiphertext = 64 << 10       // 5000 characters of text plus the attachment's key, padded
)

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
	return s.Repo.Messages(ctx, user, convID, p)
}

// Send stores the message and delivers it live to every member's tabs, and by push to the others.
// The returned message carries the sender's own key.
func (s *Service) Send(ctx context.Context, sender, convID string, out Outgoing) (Message, error) {
	if err := s.member(ctx, convID, sender); err != nil {
		return Message{}, err
	}
	members, err := s.Repo.MemberIDs(ctx, convID)
	if err != nil {
		return Message{}, err
	}
	out.Body = strings.TrimSpace(out.Body)
	if out.Ciphertext != nil {
		if err := checkSealed(out, members); err != nil {
			return Message{}, err
		}
	} else if out.Body == "" && out.MediaID == nil {
		return Message{}, core.Invalid("message_empty")
	}
	id, err := s.Repo.Send(ctx, convID, sender, out)
	if err != nil {
		return Message{}, err
	}
	m, err := s.Repo.Message(ctx, id)
	if err != nil {
		return Message{}, err
	}
	name, _ := s.Repo.DisplayName(ctx, sender)
	for _, u := range members {
		if out.Keys != nil {
			m.Key = out.Keys[u]
		}
		s.Live.Message(u, m)
		if u != sender && s.Push != nil {
			go s.Push.Push(context.WithoutCancel(ctx), u, "message", name, "/messages/"+convID)
		}
	}
	m.Key = out.Keys[sender]
	return m, nil
}

// checkSealed wants exactly one well-formed wrapped key per member, so nobody is silently left unable to read.
func checkSealed(out Outgoing, members []string) error {
	if out.Body != "" || len(out.Ciphertext) == 0 || len(out.Ciphertext) > maxCiphertext || len(out.Keys) != len(members) {
		return core.Invalid("message_invalid")
	}
	for _, u := range members {
		if len(out.Keys[u]) != wrappedKeyLen {
			return core.Invalid("message_invalid")
		}
	}
	return nil
}

// KeyPair returns the user's sealed key pair, core.ErrNotFound before setup.
func (s *Service) KeyPair(ctx context.Context, user string) (KeyPair, error) {
	return s.Repo.KeyPair(ctx, user)
}

// SetKeyPair sets up, or replaces, the user's key pair. Replacing it makes older messages unreadable to them.
func (s *Service) SetKeyPair(ctx context.Context, user string, k KeyPair) error {
	if len(k.PublicKey) != publicKeyLen || len(k.SealedKey) != sealedKeyLen || len(k.Salt) != saltLen {
		return core.Invalid("key_invalid")
	}
	return s.Repo.SetKeyPair(ctx, user, k)
}

// PublicKeys returns the members' public keys; members without one are missing from the map.
func (s *Service) PublicKeys(ctx context.Context, user, convID string) (map[string][]byte, error) {
	if err := s.member(ctx, convID, user); err != nil {
		return nil, err
	}
	return s.Repo.PublicKeys(ctx, convID)
}

func (s *Service) MarkRead(ctx context.Context, user, convID string) error {
	return s.Repo.MarkRead(ctx, convID, user)
}
