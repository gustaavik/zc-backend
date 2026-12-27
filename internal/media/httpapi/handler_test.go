package httpapi

import (
	"io"
	"net/http/httptest"
	"net/url"
	"testing"

	"zencial/internal/core"
	"zencial/internal/media"
)

type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("body was read")
	return 0, io.EOF
}

// Too large is refused before anything lands in /tmp; an encrypted file has the lower limit.
func TestTooLargeIsNotStaged(t *testing.T) {
	for url, size := range map[string]int64{"/": media.MaxVideoBytes + 2<<20, "/?encrypted=1": media.MaxBlobBytes + 2<<20} {
		r := httptest.NewRequest("POST", url, unread{t})
		r.ContentLength = size
		if err := (&Handler{}).upload(httptest.NewRecorder(), r); err == nil || err.Error() != core.Invalid("file_too_large").Error() {
			t.Errorf("%s: %v", url, err)
		}
	}
	if !staging.TryAcquire(5 << 29) {
		t.Fatal("room was not given back")
	}
	staging.Release(5 << 29)
}

// The numbers end up in an ffmpeg filter.
func TestEditIsChecked(t *testing.T) {
	for query, ok := range map[string]bool{
		"turns=1&x=0.25&y=0&width=0.75000001&height=1": true,
		"turns=4&x=0&y=0&width=1&height=1":             false,
		"turns=-1&x=0&y=0&width=1&height=1":            false,
		"turns=0&x=NaN&y=0&width=1&height=1":           false,
		"turns=0&x=0&y=0&width=Inf&height=1":           false,
		"turns=0&x=0.5&y=0&width=0.6&height=1":         false,
		"turns=0&x=0&y=0&width=0&height=1":             false,
		"turns=0&x=0&y=0&width=1":                      false,
	} {
		q, _ := url.ParseQuery(query)
		if e, err := editOf(q); (err == nil) != ok || (e != nil) != ok {
			t.Errorf("%s: %+v, %v", query, e, err)
		}
	}
	if e, err := editOf(url.Values{}); e != nil || err != nil {
		t.Errorf("no edit: %+v, %v", e, err)
	}
}
