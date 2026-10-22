package model

import (
	"database/sql/driver"
	"fmt"
	"strings"
)

// StringArray memetakan kolom Postgres text[] ke []string untuk nilai sederhana (tanpa koma,
// kutip, kurung kurawal, atau spasi -- dijaga validasi di service). Cukup untuk
// devices.capabilities; jangan dipakai untuk teks bebas.
type StringArray []string

// Value menulis literal array Postgres, mis. {delivery_state,canary}.
func (a StringArray) Value() (driver.Value, error) {
	return "{" + strings.Join(a, ",") + "}", nil
}

// Scan membaca representasi teks array dari driver.
func (a *StringArray) Scan(src any) error {
	var s string
	switch v := src.(type) {
	case nil:
		*a = StringArray{}
		return nil
	case string:
		s = v
	case []byte:
		s = string(v)
	default:
		return fmt.Errorf("StringArray: tidak bisa scan dari %T", src)
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "{"), "}")
	if s == "" {
		*a = StringArray{}
		return nil
	}
	*a = strings.Split(s, ",")
	return nil
}

// Contains: apakah nilai v ada di array.
func (a StringArray) Contains(v string) bool {
	for _, x := range a {
		if x == v {
			return true
		}
	}
	return false
}
