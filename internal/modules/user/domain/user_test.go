package domain

import (
	"strings"
	"testing"
)

func TestCredentialBoundaries(t *testing.T) {
	for _, v := range []string{"abc", "1abc", "Kelvin", "name-1", " alice", "a" + strings.Repeat("b", 32)} {
		if _, ok := Account(v); ok {
			t.Fatal("accepted", v)
		}
	}
	if name, ok := Account("Alice_01"); !ok || name != "alice_01" {
		t.Fatal(name, ok)
	}
	for _, v := range []string{strings.Repeat("x", 11), strings.Repeat("x", 65), strings.Repeat("汉", 25), string([]byte{255}) + strings.Repeat("x", 12)} {
		if Password(v) {
			t.Fatal("invalid password accepted")
		}
	}
	for _, v := range []string{strings.Repeat("x", 12), strings.Repeat("x", 64), strings.Repeat("汉", 24), "   keep spaces   "} {
		if !Password(v) {
			t.Fatal("valid password rejected")
		}
	}
	for _, v := range []string{"http://example.com/a", "https:///a", "javascript:alert(1)", ""} {
		if Avatar(&v) {
			t.Fatal("invalid avatar", v)
		}
	}
	if !Nickname(nil) || !Avatar(nil) {
		t.Fatal("clear rejected")
	}
}
