package analytics

import (
	"slices"
	"testing"
)

func TestTrackerTakeCountsEachUserOnce(t *testing.T) {
	tr := &Tracker{Online: func() []string { return []string{"a", "c"} }}
	tr.Seen("a")
	tr.Seen("b")
	tr.Seen("a")
	got := tr.take()
	slices.Sort(got)
	if !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("first minute = %v", got)
	}
	tr.Online = func() []string { return nil }
	if got := tr.take(); len(got) != 0 {
		t.Fatalf("second minute should start empty, got %v", got)
	}
}
