package types

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCleanScrapedList(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"nil is empty, not nil", nil, []string{}},
		{"placeholder pair", []string{"None found", " add some"}, []string{}},
		{"trims comma split", []string{"Sunrise", " Inc."}, []string{"Sunrise", "Inc."}},
		{"placeholders any case", []string{"NONE", "n/a", "Unknown", "x"}, []string{"x"}},
		{"drops empties", []string{"", "  ", "\t", "a"}, []string{"a"}},
		{"dedupes keeping first", []string{"b", "a", " b ", "a"}, []string{"b", "a"}},
		{"case-sensitive dedupe", []string{"A", "a"}, []string{"A", "a"}},
		{"bom trimmed like js", []string{"\ufeffx\u00a0"}, []string{"x"}},
		{"placeholder only after trim", []string{"  none found  "}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CleanScrapedList(c.in)
			assert.NotNil(t, got)
			assert.Equal(t, c.want, got)
		})
	}
}
