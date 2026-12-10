package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/EquentR/delens/internal/store"
)

func TestValidRetentionDays_边界校验(t *testing.T) {
	assert.True(t, store.ValidRetentionDays(0))
	assert.True(t, store.ValidRetentionDays(1))
	assert.True(t, store.ValidRetentionDays(180))
	assert.True(t, store.ValidRetentionDays(store.MaxRetentionDays))

	assert.False(t, store.ValidRetentionDays(-1))
	assert.False(t, store.ValidRetentionDays(store.MaxRetentionDays+1))
}
