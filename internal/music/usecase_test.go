package music

import (
	"context"
	"strings"
	"testing"

	"zencial/internal/core"
)

type fake struct{ previews int }

func (f *fake) Search(context.Context, string) ([]core.Track, error) {
	return []core.Track{{ID: "1"}}, nil
}
func (f *fake) Track(context.Context, string) (core.Track, error) { return core.Track{}, nil }
func (f *fake) Preview(context.Context, string) (string, error) {
	f.previews++
	return "https://cdn/x.mp3", nil
}

func TestSearchAndPreviewCache(t *testing.T) {
	f := &fake{}
	s := &Service{Catalog: f}
	ctx := context.Background()
	if ts, _ := s.Search(ctx, "  "); len(ts) != 0 {
		t.Fatal("blank query should give no results")
	}
	if _, err := s.Search(ctx, strings.Repeat("a", 101)); err == nil {
		t.Fatal("long query accepted")
	}
	for range 3 {
		if u, err := s.Preview(ctx, "1"); err != nil || u == "" {
			t.Fatal(u, err)
		}
	}
	if f.previews != 1 {
		t.Fatalf("preview not cached: %d catalogue calls", f.previews)
	}
}
