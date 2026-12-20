package auth

import "testing"

func TestPassword(t *testing.T) {
	h := HashPassword("correct horse battery")
	if !CheckPassword("correct horse battery", h) {
		t.Fatal("valid password rejected")
	}
	if CheckPassword("wrong", h) || CheckPassword("x", "garbage") {
		t.Fatal("invalid password accepted")
	}
}
