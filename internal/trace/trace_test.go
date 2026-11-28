package trace_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/EquentR/delens/internal/trace"
)

func TestValid(t *testing.T) {
	cases := map[string]bool{
		"abc-123_DEF.456": true,
		"a":               true,
		"":                false,
		"has space":       false,
		"换行\nnewline":     false,
		"中文":              false,
		"semi;colon":      false,
	}
	for id, want := range cases {
		assert.Equal(t, want, trace.Valid(id), "id=%q", id)
	}
	// 超长被拒绝
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	assert.False(t, trace.Valid(string(long)))
	assert.True(t, trace.Valid(string(long[:64])))
}

func TestNew_生成合法且不重复的ID(t *testing.T) {
	a, b := trace.New(), trace.New()
	assert.True(t, trace.Valid(a))
	assert.True(t, trace.Valid(b))
	assert.NotEqual(t, a, b)
}

func TestContext往返(t *testing.T) {
	ctx := trace.WithContext(context.Background(), "tid-1")
	assert.Equal(t, "tid-1", trace.FromContext(ctx))
	assert.Equal(t, "", trace.FromContext(context.Background()))
}
