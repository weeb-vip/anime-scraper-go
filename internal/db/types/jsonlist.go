// Package types holds column types shared by the repositories.
package types

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// JSONList is a string list stored as JSON text in a text column, the way
// the Node scraper's TypeORM transformers stored genres, studios and the rest.
// An unreadable value reads as an empty list rather than failing the row.
type JSONList []string

func (l JSONList) Value() (driver.Value, error) {
	if l == nil {
		return nil, nil
	}
	b, err := json.Marshal([]string(l))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (l *JSONList) Scan(src any) error {
	var raw []byte
	switch v := src.(type) {
	case nil:
		*l = nil
		return nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("JSONList: cannot scan %T", src)
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		*l = JSONList{}
		return nil
	}
	*l = out
	return nil
}
