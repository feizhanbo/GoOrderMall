package domain

import (
	"strings"
	"testing"
)

func TestAddressTextBounds(t *testing.T) {
	postal := strings.Repeat("0", 20)
	a := Address{RecipientName: strings.Repeat("张", 64), Phone: strings.Repeat("0", 20), Province: "省", City: "市", District: "区", Detail: strings.Repeat("街", 512), PostalCode: &postal}
	if !a.Valid() {
		t.Fatal("valid character boundaries rejected")
	}
	for _, field := range []*string{&a.RecipientName, &a.Phone, &a.Detail, &postal} {
		original := *field
		for _, invalid := range []string{"", original + "字", string([]byte{0xff})} {
			*field = invalid
			if a.Valid() {
				t.Fatal("invalid length or encoding accepted")
			}
		}
		*field = original
	}
	a.PostalCode = nil
	if !a.Valid() {
		t.Fatal("nullable postal code")
	}
}
