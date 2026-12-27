package moderation

import (
	"strings"
	"sync"
	"testing"
	"time"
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

func TestSanctioned(t *testing.T) {
	s := &Service{BaseURL: "https://zencial.net", Contact: "legal@zencial.net"}
	until := time.Date(2027, 1, 3, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		locale string
		x      Sanction
		want   []string
	}{
		{"da", Sanction{Kind: "suspension", Reason: "spam", Note: "Hold op", Until: &until}, []string{"03.01.2027", "svindel", "Hold op", "legal@zencial.net"}},
		{"en", Sanction{Kind: "suspension", Reason: "harassment", Until: &until}, []string{"3 January 2027", "threats"}},
		{"en", Sanction{Kind: "suspension", Reason: "name"}, []string{"no longer log in", "name are hidden"}},
		{"da", Sanction{Kind: "warning", Reason: "other", Note: "Pas på"}, []string{"advarsel", "Pas på"}},
		{"da", Sanction{Kind: "renamed", Reason: "name", NewName: "Bo (@bo_1)"}, []string{"Bo (@bo_1)", "upassende navn", "legal@zencial.net"}},
		{"en", Sanction{Kind: "renamed", Reason: "other", Note: "Too long", NewName: "Bo (@bo_1)"}, []string{"now Bo (@bo_1)", "Too long"}},
		{"en", Sanction{Kind: "content_removed"}, []string{"removed your posts"}},
	} {
		_, body := s.sanctioned(c.locale, c.x)
		for _, w := range append(c.want, "https://zencial.net/terms") {
			if !strings.Contains(body, w) {
				t.Errorf("%s %s: no %q in %q", c.locale, c.x.Kind, w, body)
			}
		}
	}
}
