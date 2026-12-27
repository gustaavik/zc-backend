package httpapi

import (
	"io"
	"net/http/httptest"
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
