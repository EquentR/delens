package adapter_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

func TestPassthroughSeverity_顺序(t *testing.T) {
	assert.Greater(t, adapter.PassthroughSeverity(domain.ReasonUnparseable), adapter.PassthroughSeverity(domain.ReasonUnsupportedFeature))
	assert.Greater(t, adapter.PassthroughSeverity(domain.ReasonUnsupportedFeature), adapter.PassthroughSeverity(domain.ReasonUnknownQuestionType))
	assert.Greater(t, adapter.PassthroughSeverity(domain.ReasonUnknownQuestionType), adapter.PassthroughSeverity(""))
}
