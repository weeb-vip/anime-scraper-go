package types

import (
	"database/sql/driver"
	"fmt"
	"strings"
)

// TextArray is a Postgres text[] column. The pgx stdlib driver hands arrays
// over in their text form ({a,b,"c d"}); this parses and writes that form.
type TextArray []string

// GormDataType: see JSONList.
func (TextArray) GormDataType() string { return "text[]" }

var arrayEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func (a TextArray) Value() (driver.Value, error) {
	if a == nil {
		return nil, nil
	}
	parts := make([]string, len(a))
	for i, s := range a {
		parts[i] = `"` + arrayEscaper.Replace(s) + `"`
	}
	return "{" + strings.Join(parts, ",") + "}", nil
}

func (a *TextArray) Scan(src any) error {
	var raw string
	switch v := src.(type) {
	case nil:
		*a = nil
		return nil
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("TextArray: cannot scan %T", src)
	}
	out, err := parseTextArray(raw)
	if err != nil {
		return err
	}
	*a = out
	return nil
}

// parseTextArray reads a one-dimensional array literal. An unquoted NULL
// element reads as "".
func parseTextArray(s string) ([]string, error) {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, fmt.Errorf("TextArray: not an array literal: %q", s)
	}
	body := s[1 : len(s)-1]
	out := []string{}
	if body == "" {
		return out, nil
	}
	var cur strings.Builder
	quoted, inQuotes, escaped := false, false, false
	flush := func() {
		v := cur.String()
		if !quoted && v == "NULL" {
			v = ""
		}
		out = append(out, v)
		cur.Reset()
		quoted = false
	}
	for _, r := range body {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			inQuotes = !inQuotes
			quoted = true
		case r == ',' && !inQuotes:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	if inQuotes || escaped {
		return nil, fmt.Errorf("TextArray: unterminated array literal: %q", s)
	}
	flush()
	return out, nil
}
