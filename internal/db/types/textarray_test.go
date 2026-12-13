package types

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTextArrayRoundTrip(t *testing.T) {
	for _, in := range []TextArray{{}, {"anilist", "myanimelist"}, {`a "q"`, `b\c`, "d,e", "NULL"}} {
		v, err := in.Value()
		require.NoError(t, err)
		var out TextArray
		require.NoError(t, out.Scan(v))
		assert.Equal(t, in, out)
	}
}

func TestTextArrayScan(t *testing.T) {
	var a TextArray
	require.NoError(t, a.Scan([]byte("{anilist,myanimelist}")))
	assert.Equal(t, TextArray{"anilist", "myanimelist"}, a)
	require.NoError(t, a.Scan("{x,NULL}"))
	assert.Equal(t, TextArray{"x", ""}, a)
	require.NoError(t, a.Scan(nil))
	assert.Nil(t, a)
	assert.Error(t, a.Scan("nope"))
	assert.Error(t, a.Scan(`{"open}`))
	assert.Error(t, a.Scan(1))
	v, err := TextArray(nil).Value()
	require.NoError(t, err)
	assert.Nil(t, v)
}
