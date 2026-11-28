package adminapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
)

func TestProbeBody形状符合协议(t *testing.T) {
	// System One：model + state + questions（对象）。
	b := probeBody(domain.ProtocolSystemOne, "jev-latest")
	var s1 struct {
		Model     string         `json:"model"`
		State     string         `json:"state"`
		Questions map[string]any `json:"questions"`
	}
	require.NoError(t, json.Unmarshal(b, &s1))
	assert.Equal(t, "jev-latest", s1.Model)
	assert.NotEmpty(t, s1.State)
	assert.NotEmpty(t, s1.Questions)

	// Decisions：model + input + questions（数组）。
	b = probeBody(domain.ProtocolDecisions, "gpt-6-luna")
	var d struct {
		Model     string `json:"model"`
		Input     string `json:"input"`
		Questions []any  `json:"questions"`
	}
	require.NoError(t, json.Unmarshal(b, &d))
	assert.Equal(t, "gpt-6-luna", d.Model)
	assert.NotEmpty(t, d.Input)
	assert.NotEmpty(t, d.Questions)
}

func TestProbeBody空模型名回退占位(t *testing.T) {
	b := probeBody(domain.ProtocolSystemOne, "")
	var s struct {
		Model string `json:"model"`
	}
	require.NoError(t, json.Unmarshal(b, &s))
	assert.Equal(t, "delens-probe", s.Model, "空模型名回退为占位，保证探测体仍含必填 model")
}
