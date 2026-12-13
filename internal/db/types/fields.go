package types

import (
	"database/sql/driver"
	"math"
	"reflect"
	"strings"
	"time"
)

// The Node scraper's repositories decide which of a body's fields to write in
// one of two ways, and the Go port has to reproduce both exactly:
//
//   - anime, anime_seasons and myanimelist_link drop every falsy field
//     (`!body[key]` in JS): nil, "", 0, false. An empty list is kept, since
//     [] is truthy in JS.
//   - work, the character, staff and link tables drop only null/undefined
//     (`save({...found, ...data})`, omitEmpty). In Go "not given" is a nil
//     pointer or nil slice; a non-pointer string has no undefined, so an empty
//     one is read as not given too.

// Keep decides whether a struct field's value is written.
type Keep func(v reflect.Value) bool

// Truthy is JS truthiness: what survives `!body[key]`.
func Truthy(v reflect.Value) bool {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.String:
		return v.Len() > 0
	case reflect.Bool:
		return v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint() != 0
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		return f != 0 && !math.IsNaN(f)
	case reflect.Slice, reflect.Map:
		return !v.IsNil()
	case reflect.Struct:
		if t, ok := v.Interface().(time.Time); ok {
			return !t.IsZero()
		}
		return true
	}
	return true
}

// Defined is "not null/undefined": a nil pointer or slice, a zero time and an
// empty non-pointer string are not given; everything else is, including a
// pointer to "" or 0.
func Defined(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map:
		return !v.IsNil()
	case reflect.String:
		return v.Len() > 0
	case reflect.Struct:
		if t, ok := v.Interface().(time.Time); ok {
			return !t.IsZero()
		}
	}
	return true
}

// InsertValue is what a new row is seeded with: every given pointer and slice,
// and every non-pointer scalar even when empty (a NOT NULL column like
// anime_character.role must get a value). Zero times are left to the column
// default.
func InsertValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map:
		return !v.IsNil()
	case reflect.Struct:
		if t, ok := v.Interface().(time.Time); ok {
			return !t.IsZero()
		}
	}
	return true
}

// All keeps every field.
func All(reflect.Value) bool { return true }

// Columns maps a gorm-tagged struct (or pointer to one) to column -> value for
// the fields keep accepts, skipping the columns in exclude. Pointers are
// dereferenced and named string types become plain strings, so the values go
// straight to the driver; driver.Valuer types (JSONList) are passed as is.
func Columns(model any, keep Keep, exclude ...string) map[string]any {
	out := map[string]any{}
	v := reflect.ValueOf(model)
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return out
		}
		v = v.Elem()
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		col := ColumnName(f)
		if col == "" || contains(exclude, col) {
			continue
		}
		fv := v.Field(i)
		if !keep(fv) {
			continue
		}
		out[col] = DriverValue(fv)
	}
	return out
}

// ColumnName is the gorm `column:` tag of a struct field, or "".
func ColumnName(f reflect.StructField) string {
	for _, part := range strings.Split(f.Tag.Get("gorm"), ";") {
		if name, ok := strings.CutPrefix(part, "column:"); ok {
			return name
		}
	}
	return ""
}

// DriverValue unwraps a field value for the database driver.
func DriverValue(v reflect.Value) any {
	if v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		if _, ok := v.Interface().(driver.Valuer); ok {
			return v.Interface()
		}
		v = v.Elem()
	}
	if _, ok := v.Interface().(driver.Valuer); ok {
		return v.Interface()
	}
	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int()
	case reflect.Float32, reflect.Float64:
		return v.Float()
	case reflect.Bool:
		return v.Bool()
	}
	return v.Interface()
}

// SameValue reports whether two column values (as produced by Columns) are
// equal, the way TypeORM's save decides a column did not change.
func SameValue(a, b any) bool {
	if at, ok := a.(time.Time); ok {
		bt, ok := b.(time.Time)
		return ok && at.Equal(bt)
	}
	if av, ok := a.(driver.Valuer); ok {
		bv, ok := b.(driver.Valuer)
		if !ok {
			return false
		}
		x, errA := av.Value()
		y, errB := bv.Value()
		return errA == nil && errB == nil && reflect.DeepEqual(x, y)
	}
	return reflect.DeepEqual(a, b)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
