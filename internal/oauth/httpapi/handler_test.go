package httpapi

import "testing"

func TestAppleName(t *testing.T) {
	for in, want := range map[string]string{
		`{"name":{"firstName":"Åse","lastName":"Holm"},"email":"a@example.dk"}`: "Åse Holm",
		`{"name":{"firstName":"Åse"}}`:                                          "Åse",
		`{"email":"a@example.dk"}`:                                              "",
		"":                                                                      "",
		"not json":                                                              "",
	} {
		if got := appleName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
