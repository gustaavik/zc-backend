package invites

import "testing"

func TestCodes(t *testing.T) {
	c := newCode()
	if len(c) != 8 || Normalize(c) != c {
		t.Fatalf("bad code %q", c)
	}
	if got := Normalize(" k7pm-3qxd\n"); got != "K7PM3QXD" {
		t.Fatalf("Normalize = %q", got)
	}
}
