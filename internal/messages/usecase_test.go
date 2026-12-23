package messages

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"zencial/internal/core"
)

type fake struct {
	Repository
	sent     Outgoing
	reaction *Reaction
}

// "x" is a stranger to every conversation.
func (*fake) AnyBlocked(context.Context, string, []string) (bool, error) { return false, nil }
func (f *fake) IsMember(_ context.Context, _, u string) (bool, error)    { return u != "x", nil }
func (f *fake) MemberIDs(context.Context, string) ([]string, error)      { return []string{"a", "b"}, nil }
func (f *fake) Send(_ context.Context, _, _ string, o Outgoing) (string, error) {
	f.sent = o
	return "m", nil
}

// Message "sealed" is end-to-end encrypted, any other is plaintext.
func (f *fake) Message(_ context.Context, id string) (Message, error) {
	m := Message{ID: id, ConversationID: "c"}
	if id == "sealed" {
		m.Ciphertext = []byte("ct")
	}
	return m, nil
}
func (f *fake) SetReaction(_ context.Context, _ string, r Reaction) error {
	f.reaction = &r
	return nil
}
func (f *fake) DeleteReaction(context.Context, string, string) error { f.reaction = nil; return nil }
func (f *fake) DisplayName(context.Context, string) (string, error)  { return "", nil }

type liveLog map[string][]byte

func (l liveLog) Message(u string, m Message)        { l[u] = m.Key }
func (l liveLog) Reaction(u string, e ReactionEvent) { l[u] = []byte(e.MessageID) }

func TestSendSealed(t *testing.T) {
	key := func(b byte) []byte { return bytes.Repeat([]byte{b}, wrappedKeyLen) }
	ok := Outgoing{Ciphertext: []byte("ct"), Keys: map[string][]byte{"a": key(1), "b": key(2)}}
	for name, out := range map[string]Outgoing{
		"missing member": {Ciphertext: []byte("ct"), Keys: map[string][]byte{"a": key(1)}},
		"stranger":       {Ciphertext: []byte("ct"), Keys: map[string][]byte{"a": key(1), "x": key(2)}},
		"short key":      {Ciphertext: []byte("ct"), Keys: map[string][]byte{"a": key(1), "b": {2}}},
		"plaintext too":  {Body: "hi", Ciphertext: []byte("ct"), Keys: ok.Keys},
		"empty":          {},
	} {
		s := &Service{Repo: &fake{}, Live: liveLog{}}
		if _, err := s.Send(context.Background(), "a", "c", out); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	live := liveLog{}
	s := &Service{Repo: &fake{}, Live: live}
	m, err := s.Send(context.Background(), "a", "c", ok)
	if err != nil {
		t.Fatal(err)
	}
	// Each reader gets only their own wrapped key.
	if !bytes.Equal(live["a"], key(1)) || !bytes.Equal(live["b"], key(2)) || !bytes.Equal(m.Key, key(1)) {
		t.Errorf("keys delivered wrong: %v", live)
	}
}

func TestReact(t *testing.T) {
	sealedCT := bytes.Repeat([]byte{7}, reactionLen)
	for name, c := range map[string]struct {
		user, msg string
		r         Reaction
	}{
		"plain text on a sealed message": {"a", "sealed", Reaction{Emoji: "👍"}},
		"short ciphertext":               {"a", "sealed", Reaction{Ciphertext: []byte{1}}},
		"ciphertext on a plain message":  {"a", "plain", Reaction{Ciphertext: sealedCT}},
		"word":                           {"a", "plain", Reaction{Emoji: "lol"}},
		"emoji and text":                 {"a", "plain", Reaction{Emoji: "👍 ok"}},
		"digit alone":                    {"a", "plain", Reaction{Emoji: "1"}},
		"ascii punctuation":              {"a", "plain", Reaction{Emoji: "!?"}},
		"too long":                       {"a", "plain", Reaction{Emoji: strings.Repeat("👍", 9)}},
	} {
		s := &Service{Repo: &fake{}, Live: liveLog{}}
		if err := s.React(context.Background(), c.user, c.msg, c.r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	s := &Service{Repo: &fake{}, Live: liveLog{}}
	if err := s.React(context.Background(), "x", "plain", Reaction{Emoji: "👍"}); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("stranger reacted: %v", err)
	}

	for _, e := range []string{"👍", "❤️", "👨‍👩‍👧‍👦", "🇩🇰", "1️⃣", "👋🏽", "‼️", "↔️"} {
		f, live := &fake{}, liveLog{}
		s := &Service{Repo: f, Live: live}
		if err := s.React(context.Background(), "a", "plain", Reaction{Emoji: e}); err != nil {
			t.Errorf("%q rejected: %v", e, err)
			continue
		}
		if f.reaction.UserID != "a" || f.reaction.Emoji != e || live["b"] == nil {
			t.Errorf("%q: stored %+v, live %v", e, f.reaction, live)
		}
	}

	f := &fake{}
	s = &Service{Repo: f, Live: liveLog{}}
	if err := s.React(context.Background(), "b", "sealed", Reaction{Emoji: "ignored", Ciphertext: sealedCT}); err != nil {
		t.Fatal(err)
	}
	if f.reaction.Emoji != "" || !bytes.Equal(f.reaction.Ciphertext, sealedCT) {
		t.Errorf("sealed reaction stored with plain text: %+v", f.reaction)
	}
	if err := s.Unreact(context.Background(), "b", "sealed"); err != nil || f.reaction != nil {
		t.Errorf("unreact: %v %+v", err, f.reaction)
	}
}
