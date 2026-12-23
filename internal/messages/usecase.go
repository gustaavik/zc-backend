package messages

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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
	reactionLen   = 12 + 64 + 16   // AES-GCM iv, emoji padded to 64 bytes, tag
	maxEmoji      = 32             // bytes; the longest emoji (family + skin tones) fits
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
	if err := s.unblocked(ctx, me, ids); err != nil {
		return Conversation{}, err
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

// unblocked fails when there is a block between user and any of members.
func (s *Service) unblocked(ctx context.Context, user string, members []string) error {
	blocked, err := s.Repo.AnyBlocked(ctx, user, members)
	if err == nil && blocked {
		return core.Invalid("blocked")
	}
	return err
}

// writable returns the conversation's members if user may write in it. A block closes a conversation between two;
// in a group it would silence people for everyone else.
func (s *Service) writable(ctx context.Context, convID, user string) ([]string, error) {
	if err := s.member(ctx, convID, user); err != nil {
		return nil, err
	}
	members, err := s.Repo.MemberIDs(ctx, convID)
	if err == nil && len(members) == 2 {
		err = s.unblocked(ctx, user, members)
	}
	return members, err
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
	members, err := s.writable(ctx, convID, sender)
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

// React sets the user's reaction to a message, replacing any earlier one, and tells every member's tabs.
// A reaction to an encrypted message must be encrypted too, so a client bug can't leak it in plain text.
func (s *Service) React(ctx context.Context, user, messageID string, r Reaction) error {
	m, err := s.Repo.Message(ctx, messageID)
	if err != nil {
		return err
	}
	if _, err := s.writable(ctx, m.ConversationID, user); err != nil {
		return err
	}
	if m.Ciphertext != nil {
		if len(r.Ciphertext) != reactionLen {
			return core.Invalid("reaction_invalid")
		}
		r.Emoji = ""
	} else if r.Ciphertext != nil || !isEmoji(r.Emoji) {
		return core.Invalid("reaction_invalid")
	}
	r.UserID = user
	if err := s.Repo.SetReaction(ctx, messageID, r); err != nil {
		return err
	}
	return s.broadcast(ctx, ReactionEvent{ConversationID: m.ConversationID, MessageID: messageID, Reaction: r})
}

// Unreact removes the user's reaction to a message.
func (s *Service) Unreact(ctx context.Context, user, messageID string) error {
	m, err := s.Repo.Message(ctx, messageID)
	if err != nil {
		return err
	}
	if err := s.member(ctx, m.ConversationID, user); err != nil {
		return err
	}
	if err := s.Repo.DeleteReaction(ctx, messageID, user); err != nil {
		return err
	}
	return s.broadcast(ctx, ReactionEvent{ConversationID: m.ConversationID, MessageID: messageID, Reaction: Reaction{UserID: user}, Removed: true})
}

func (s *Service) broadcast(ctx context.Context, e ReactionEvent) error {
	members, err := s.Repo.MemberIDs(ctx, e.ConversationID)
	if err != nil {
		return err
	}
	for _, u := range members {
		s.Live.Reaction(u, e)
	}
	return nil
}

// isEmoji is a loose check for one emoji: Go has no grapheme splitting, so the browser checks exactly.
// It wants a non-ASCII symbol or punctuation mark (‼️ and ↔️ aren't "other symbols"), or the keycap
// mark for 1️⃣, and no letters, spaces or control characters.
func isEmoji(s string) bool {
	if s == "" || len(s) > maxEmoji || !utf8.ValidString(s) {
		return false
	}
	symbol := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
		symbol = symbol || r > unicode.MaxASCII && (unicode.IsSymbol(r) || unicode.IsPunct(r)) || r == '\u20e3'
	}
	return symbol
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
