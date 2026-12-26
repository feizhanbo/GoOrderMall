package domain

import "unicode/utf8"

const AddressLimit = 20

type Address struct {
	ID                                                     uint64
	RecipientName, Phone, Province, City, District, Detail string
	PostalCode                                             *string
	Default                                                bool
}

func addressText(s string, max int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= max
}
func (a Address) Valid() bool {
	return addressText(a.RecipientName, 64) && addressText(a.Phone, 20) && addressText(a.Province, 64) && addressText(a.City, 64) && addressText(a.District, 64) && addressText(a.Detail, 512) && (a.PostalCode == nil || addressText(*a.PostalCode, 20))
}
