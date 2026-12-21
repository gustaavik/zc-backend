package moderation

import (
	"strings"
	"sync"
	"testing"
)

type mails struct {
	sync.Mutex
	to, body []string
}

func (m *mails) Send(to, _, body string) error {
	m.Lock()
	defer m.Unlock()
	m.to, m.body = append(m.to, to), append(m.body, body)
	return nil
}

func TestInform(t *testing.T) {
	m := &mails{}
	s := &Service{Mail: m, BaseURL: "https://zencial.net", Contact: "legal@zencial.net"}
	author := &Contact{"a@x.dk", "da"}
	notices := []Notice{{Contact{"r@x.dk", "en"}, "spam link"}}

	s.inform("post", true, author, notices)
	if len(m.to) != 2 || m.to[0] != "a@x.dk" || !strings.Contains(m.body[0], "spam link") || !strings.Contains(m.body[0], "legal@zencial.net") {
		t.Fatalf("removal: %q %q", m.to, m.body)
	}
	if !strings.Contains(m.body[1], "removed it") {
		t.Fatalf("reporter should hear it was removed: %q", m.body[1])
	}

	m.to, m.body = nil, nil
	s.inform("post", false, author, notices) // dismissed: the author isn't told
	if len(m.to) != 1 || m.to[0] != "r@x.dk" || !strings.Contains(m.body[0], "stays up") {
		t.Fatalf("dismiss: %q %q", m.to, m.body)
	}
}
