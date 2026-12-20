package messages

import (
	"bytes"
	"context"
	"testing"
)

type fake struct {
	Repository
	sent Outgoing
}

func (f *fake) IsMember(context.Context, string, string) (bool, error) { return true, nil }
func (f *fake) MemberIDs(context.Context, string) ([]string, error)    { return []string{"a", "b"}, nil }
func (f *fake) Send(_ context.Context, _, _ string, o Outgoing) (string, error) {
	f.sent = o
	return "m", nil
}
func (f *fake) Message(context.Context, string) (Message, error)    { return Message{ID: "m"}, nil }
func (f *fake) DisplayName(context.Context, string) (string, error) { return "", nil }

type liveLog map[string][]byte

func (l liveLog) Message(u string, m Message) { l[u] = m.Key }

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
