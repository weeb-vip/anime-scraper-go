package types

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type kind string

type row struct {
	ID      string     `gorm:"column:id;primaryKey"`
	Name    string     `gorm:"column:name"`
	Title   *string    `gorm:"column:title"`
	Count   *int       `gorm:"column:count"`
	Score   *float64   `gorm:"column:score"`
	Flag    *bool      `gorm:"column:flag"`
	Kind    *kind      `gorm:"column:kind"`
	Plain   int        `gorm:"column:plain"`
	List    JSONList   `gorm:"column:list"`
	When    *time.Time `gorm:"column:when"`
	Created time.Time  `gorm:"column:created_at"`
	NoTag   string
}

func ptr[T any](v T) *T { return &v }

func TestTruthyMatchesJS(t *testing.T) {
	now := time.Now()
	truthy := []any{"a", ptr("a"), ptr(1), ptr(-1), ptr(0.5), ptr(true), JSONList{}, JSONList{"x"}, ptr(now), now}
	falsy := []any{"", ptr(""), ptr(0), ptr(0.0), ptr(false), (*string)(nil), JSONList(nil), (*time.Time)(nil), time.Time{}, 0}
	for _, v := range truthy {
		assert.True(t, Truthy(reflect.ValueOf(v)), "%#v should be truthy", v)
	}
	for _, v := range falsy {
		assert.False(t, Truthy(reflect.ValueOf(v)), "%#v should be falsy", v)
	}
}

func TestColumnsTruthyDropsFalsy(t *testing.T) {
	in := row{
		ID: "", Name: "n", Title: ptr(""), Count: ptr(0), Score: ptr(1.5), Flag: ptr(false),
		Kind: ptr(kind("tv")), Plain: 0, List: JSONList{}, NoTag: "ignored",
	}
	got := Columns(&in, Truthy, "created_at")
	assert.Equal(t, map[string]any{"name": "n", "score": 1.5, "kind": "tv", "list": JSONList{}}, got)
}

func TestColumnsDefinedKeepsZeroBehindPointers(t *testing.T) {
	in := row{Name: "", Title: ptr(""), Count: ptr(0), Flag: ptr(false), Plain: 0}
	got := Columns(in, Defined, "created_at")
	assert.Equal(t, map[string]any{"title": "", "count": int64(0), "flag": false, "plain": int64(0)}, got)
}

func TestColumnsInsertValueKeepsEmptyScalars(t *testing.T) {
	got := Columns(row{}, InsertValue, "created_at")
	assert.Equal(t, map[string]any{"id": "", "name": "", "plain": int64(0)}, got)
}

func TestSameValue(t *testing.T) {
	a := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.True(t, SameValue(a, a.In(time.FixedZone("x", 3600))))
	assert.True(t, SameValue(JSONList{"a"}, JSONList{"a"}))
	assert.False(t, SameValue(JSONList{"a"}, JSONList{"b"}))
	assert.True(t, SameValue(int64(3), int64(3)))
	assert.False(t, SameValue("a", nil))
}
