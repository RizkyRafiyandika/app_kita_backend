package model

import (
	"database/sql/driver"
	"fmt"
	"time"
)

type DateOnly time.Time

const dateOnlyLayout = "2006-01-02"

func (d DateOnly) MarshalJSON() ([]byte, error) {
	return []byte(`"` + time.Time(d).Format(dateOnlyLayout) + `"`), nil
}

func (d *DateOnly) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" {
		return nil
	}
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return fmt.Errorf("DateOnly: mau format JSON \"YYYY-MM-DD\", dapat %s", s)
	}
	t, err := time.Parse(dateOnlyLayout, s[1:len(s)-1])
	if err != nil {
		return err
	}
	*d = DateOnly(t)
	return nil
}

// Scan: sql.Scanner, supaya pgx/GORM bisa baca kolom Postgres `date` langsung ke DateOnly.
func (d *DateOnly) Scan(src any) error {
	switch v := src.(type) {
	case time.Time:
		*d = DateOnly(v)
		return nil
	case nil:
		return nil
	default:
		return fmt.Errorf("DateOnly: tidak bisa scan dari %T", src)
	}
}

// Value: driver.Valuer, supaya pgx/GORM bisa tulis DateOnly ke kolom `date`.
func (d DateOnly) Value() (driver.Value, error) {
	return time.Time(d), nil
}

func (d DateOnly) String() string {
	return time.Time(d).Format(dateOnlyLayout)
}
