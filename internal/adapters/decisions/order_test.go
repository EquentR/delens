package decisions_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// topKeys 按书写顺序返回 JSON 对象的顶层键。
func topKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	_, err := dec.Token()
	require.NoError(t, err)
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		require.NoError(t, err)
		keys = append(keys, k.(string))
		var skip json.RawMessage
		require.NoError(t, dec.Decode(&skip))
	}
	return keys
}

// ADR-0007：除追加注入题与剥离答案外，不改动调用方请求/上游响应的其他内容，包括顶层字段顺序。
func TestInject_保持顶层字段书写顺序(t *testing.T) {
	req := mustParse(t, mixedBody)
	inj, err := newAdapter().Inject(req, injectSpecs)
	require.NoError(t, err)
	assert.Equal(t, topKeys(t, req.Raw), topKeys(t, inj.Raw))
}

func TestAssemble_保持上游响应顶层字段顺序(t *testing.T) {
	inj := injected(t)
	up := response(usageFull, a0, a1, a2, a3, a4, i0, i1, i2)
	out, err := newAdapter().Assemble(inj, up, nil)
	require.NoError(t, err)
	assert.Equal(t, topKeys(t, up), topKeys(t, out))
}
