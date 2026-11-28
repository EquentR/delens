package fixture_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/fixture"
)

// fx 构造一个 fixture JSON 文本。extra 用于追加/覆盖字段（以完整替换的方式给出）。
func fx(id, protocol, qtype, kind, status, level string, withBody bool) string {
	body := ""
	if withBody {
		body = `"body": {"type": "` + qtype + `"},`
	}
	return `{
  "id": "` + id + `",
  "protocol": "` + protocol + `",
  "questionType": "` + qtype + `",
  "kind": "` + kind + `",
  "status": "` + status + `",
  "provenance": {
    "level": "` + level + `",
    "sources": ["https://example.com/doc"],
    "retrievedAt": "2026-11-28",
    "upstream": "示例上游 v1"
  },
  ` + body + `
  "notes": "测试用合成数据"
}`
}

func mapFS(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, content := range files {
		m[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return m
}

func mustLoad(t *testing.T, files map[string]string) fixture.Set {
	t.Helper()
	set, err := fixture.Load(mapFS(files))
	require.NoError(t, err)
	return set
}

func TestLoad_合法fixture被加载(t *testing.T) {
	set := mustLoad(t, map[string]string{
		"a/noul-request.json":  fx("s1.noul.req", "system_one", "noul", "request", "verified", "doc-derived", true),
		"a/noul-response.json": fx("s1.noul.resp", "system_one", "noul", "response", "verified", "captured", true),
	})
	all := set.All()
	require.Len(t, all, 2)
	assert.Equal(t, "s1.noul.req", all[0].ID) // 按 ID 排序，保证确定性
	assert.Equal(t, fixture.KindRequest, all[0].Kind)
	assert.Equal(t, fixture.LevelDocDerived, all[0].Provenance.Level)
	assert.Equal(t, fixture.LevelCaptured, all[1].Provenance.Level)
	assert.JSONEq(t, `{"type":"noul"}`, string(all[0].Body))
}

func TestLoad_忽略非JSON文件并递归子目录(t *testing.T) {
	set := mustLoad(t, map[string]string{
		"deep/er/x.json": fx("x.1", "p", "noul", "request", "verified", "doc-derived", true),
		"README.md":      "# 说明",
		"notes.txt":      "忽略",
	})
	assert.Len(t, set.All(), 1)
}

func TestLoad_pending允许缺少body(t *testing.T) {
	set := mustLoad(t, map[string]string{
		"e.json": fx("s1.err.400", "system_one", "", "error", "pending", "doc-derived", false),
	})
	require.Len(t, set.All(), 1)
	assert.Equal(t, fixture.StatusPending, set.All()[0].Status)
}

func TestLoad_非法fixture被拒绝并指出文件与字段(t *testing.T) {
	good := fx("ok.1", "system_one", "noul", "request", "verified", "doc-derived", true)
	cases := []struct {
		name    string
		content string
		wants   []string
	}{
		{"未知字段", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{},"surprise":1}`, []string{"bad.json", "surprise"}},
		{"缺少provenance", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"request","status":"verified","body":{}}`, []string{"bad.json", "provenance"}},
		{"缺少id", `{"protocol":"p","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "id"}},
		{"缺少protocol", `{"id":"a.1","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "protocol"}},
		{"非法id", `{"id":"Bad ID","protocol":"p","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "id"}},
		{"非法kind", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"weird","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "kind"}},
		{"非法status", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"request","status":"maybe","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "status"}},
		{"非法level", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"guess","sources":["u"],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "provenance.level"}},
		{"空sources", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":[],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "provenance.sources"}},
		{"retrievedAt格式错误", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"yesterday"},"body":{}}`, []string{"bad.json", "provenance.retrievedAt"}},
		{"verified缺少body", `{"id":"a.1","protocol":"p","questionType":"noul","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"}}`, []string{"bad.json", "body"}},
		{"不是JSON", `not json`, []string{"bad.json"}},
		{"request缺少questionType", `{"id":"a.1","protocol":"p","kind":"request","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{}}`, []string{"bad.json", "questionType"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := fixture.Load(mapFS(map[string]string{"good.json": good, "bad.json": tc.content}))
			require.Error(t, err)
			for _, w := range tc.wants {
				assert.Contains(t, err.Error(), w)
			}
			assert.NotContains(t, err.Error(), "good.json")
		})
	}
}

func TestLoad_同一集合内重复id被拒绝(t *testing.T) {
	_, err := fixture.Load(mapFS(map[string]string{
		"a.json": fx("dup.1", "p", "noul", "request", "verified", "doc-derived", true),
		"b.json": fx("dup.1", "p", "noul", "response", "verified", "doc-derived", true),
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "dup.1")
}

func TestLoad_error类fixture允许不带questionType(t *testing.T) {
	set := mustLoad(t, map[string]string{
		"e.json": `{"id":"e.400","protocol":"p","kind":"error","status":"verified","provenance":{"level":"doc-derived","sources":["u"],"retrievedAt":"2026-11-28"},"body":{"error":"x"}}`,
	})
	assert.Len(t, set.All(), 1)
}

func registryWith(t *testing.T, files map[string]string) *fixture.Registry {
	t.Helper()
	reg := fixture.NewRegistry()
	require.NoError(t, reg.Register(mustLoad(t, files)))
	return reg
}

func TestCoverage_需要已验证的请求与响应fixture(t *testing.T) {
	reg := registryWith(t, map[string]string{
		"1.json": fx("s.noul.req", "system_one", "noul", "request", "verified", "doc-derived", true),
		"2.json": fx("s.noul.resp", "system_one", "noul", "response", "verified", "doc-derived", true),
		"3.json": fx("s.choice.req", "system_one", "choice", "request", "verified", "doc-derived", true),
	})

	cov := reg.Coverage("system_one", "noul", fixture.LevelDocDerived)
	assert.True(t, cov.Covered)
	assert.Equal(t, fixture.LevelDocDerived, cov.Level)
	assert.Equal(t, []string{"s.noul.req", "s.noul.resp"}, cov.FixtureIDs)

	// 只有请求没有响应：不算覆盖。
	assert.False(t, reg.Coverage("system_one", "choice", fixture.LevelDocDerived).Covered)
	// 不存在的类型、不同协议：不覆盖。
	assert.False(t, reg.Coverage("system_one", "score", fixture.LevelDocDerived).Covered)
	assert.False(t, reg.Coverage("decisions", "noul", fixture.LevelDocDerived).Covered)
}

func TestCoverage_pending不计入覆盖(t *testing.T) {
	reg := registryWith(t, map[string]string{
		"1.json": fx("s.score.req", "system_one", "score", "request", "verified", "doc-derived", true),
		"2.json": fx("s.score.resp", "system_one", "score", "response", "pending", "doc-derived", true),
	})
	cov := reg.Coverage("system_one", "score", fixture.LevelDocDerived)
	assert.False(t, cov.Covered)
	assert.Empty(t, cov.FixtureIDs)
}

func TestCoverage_最小出处等级过滤(t *testing.T) {
	reg := registryWith(t, map[string]string{
		"1.json": fx("a.req", "p", "noul", "request", "verified", "captured", true),
		"2.json": fx("a.resp", "p", "noul", "response", "verified", "doc-derived", true),
	})
	// 覆盖等级取请求与响应中较低者。
	cov := reg.Coverage("p", "noul", fixture.LevelDocDerived)
	assert.True(t, cov.Covered)
	assert.Equal(t, fixture.LevelDocDerived, cov.Level)

	cov = reg.Coverage("p", "noul", fixture.LevelCaptured)
	assert.False(t, cov.Covered, "响应仅为 doc-derived，不满足 captured 门槛")
	assert.Equal(t, fixture.LevelDocDerived, cov.Level, "仍报告实际达到的等级")
}

func TestCoverage_captured可替代doc_derived(t *testing.T) {
	reg := registryWith(t, map[string]string{
		"1.json": fx("a.req", "p", "noul", "request", "verified", "doc-derived", true),
		"2.json": fx("a.resp.doc", "p", "noul", "response", "verified", "doc-derived", true),
		"3.json": fx("a.resp.cap", "p", "noul", "response", "verified", "captured", true),
		"4.json": fx("a.req.cap", "p", "noul", "request", "verified", "captured", true),
	})
	cov := reg.Coverage("p", "noul", fixture.LevelCaptured)
	assert.True(t, cov.Covered)
	assert.Equal(t, fixture.LevelCaptured, cov.Level)
}

func TestRegister_跨集合重复id被拒绝(t *testing.T) {
	reg := fixture.NewRegistry()
	require.NoError(t, reg.Register(mustLoad(t, map[string]string{
		"1.json": fx("same.id", "p", "noul", "request", "verified", "doc-derived", true),
	})))
	err := reg.Register(mustLoad(t, map[string]string{
		"2.json": fx("same.id", "q", "noul", "request", "verified", "doc-derived", true),
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "same.id")
}

func TestRegister_多个包可分别注册各自的集合(t *testing.T) {
	reg := fixture.NewRegistry()
	require.NoError(t, reg.Register(mustLoad(t, map[string]string{
		"1.json": fx("s.req", "system_one", "noul", "request", "verified", "doc-derived", true),
		"2.json": fx("s.resp", "system_one", "noul", "response", "verified", "doc-derived", true),
	})))
	require.NoError(t, reg.Register(mustLoad(t, map[string]string{
		"1.json": fx("d.req", "decisions", "predicate", "request", "verified", "doc-derived", true),
		"2.json": fx("d.resp", "decisions", "predicate", "response", "verified", "doc-derived", true),
	})))
	assert.True(t, reg.Coverage("system_one", "noul", fixture.LevelDocDerived).Covered)
	assert.True(t, reg.Coverage("decisions", "predicate", fixture.LevelDocDerived).Covered)
}

func TestReport_包含等级与pending标注(t *testing.T) {
	reg := registryWith(t, map[string]string{
		"1.json": fx("s.noul.req", "system_one", "noul", "request", "verified", "doc-derived", true),
		"2.json": fx("s.noul.resp", "system_one", "noul", "response", "verified", "doc-derived", true),
		"3.json": fx("s.box.req", "system_one", "box", "request", "pending", "doc-derived", false),
	})
	rep := reg.Report(fixture.LevelDocDerived)
	require.Len(t, rep.Entries, 2)

	// 按协议、问题类型排序：box 在 noul 之前。
	box, noul := rep.Entries[0], rep.Entries[1]
	assert.Equal(t, "box", box.QuestionType)
	assert.False(t, box.Covered)
	assert.Equal(t, 1, box.Pending)
	assert.Equal(t, 0, box.Verified)

	assert.Equal(t, "noul", noul.QuestionType)
	assert.True(t, noul.Covered)
	assert.Equal(t, fixture.LevelDocDerived, noul.Level)
	assert.Equal(t, 2, noul.Verified)

	text := rep.Text()
	assert.Contains(t, text, "system_one")
	assert.Contains(t, text, "doc-derived")
	assert.Contains(t, text, "pending")

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(rep.JSON(), &decoded))
	assert.Contains(t, decoded, "entries")
}

func TestLoad_自带的合成testdata可以加载(t *testing.T) {
	set, err := fixture.LoadDir("testdata/synthetic")
	require.NoError(t, err)
	assert.NotEmpty(t, set.All())
}

func TestLevel_排序(t *testing.T) {
	assert.True(t, fixture.LevelCaptured.AtLeast(fixture.LevelDocDerived))
	assert.True(t, fixture.LevelDocDerived.AtLeast(fixture.LevelDocDerived))
	assert.False(t, fixture.LevelDocDerived.AtLeast(fixture.LevelCaptured))
}

func TestHasSafeResponse_只认已验证且满足等级的safe_response(t *testing.T) {
	reg := registryWith(t, map[string]string{
		"1.json": fx("s.noul.safe", "system_one", "noul", "safe_response", "verified", "doc-derived", true),
		"2.json": fx("s.choice.safe", "system_one", "choice", "safe_response", "pending", "doc-derived", true),
		"3.json": fx("s.score.safe", "system_one", "score", "safe_response", "verified", "doc-derived", true),
		"4.json": fx("s.score.safe2", "system_one", "score", "safe_response", "verified", "captured", true),
		"5.json": fx("s.box.req", "system_one", "box", "request", "verified", "captured", true),
	})
	assert.True(t, reg.HasSafeResponse("system_one", "noul", fixture.LevelDocDerived))
	assert.False(t, reg.HasSafeResponse("system_one", "noul", fixture.LevelCaptured), "等级不足")
	assert.False(t, reg.HasSafeResponse("system_one", "choice", fixture.LevelDocDerived), "pending 不计入")
	assert.True(t, reg.HasSafeResponse("system_one", "score", fixture.LevelCaptured), "存在 captured 的 safe_response")
	assert.False(t, reg.HasSafeResponse("system_one", "box", fixture.LevelDocDerived), "request 不是 safe_response")
	assert.False(t, reg.HasSafeResponse("decisions", "noul", fixture.LevelDocDerived), "协议隔离")
	assert.False(t, reg.HasSafeResponse("system_one", "unknown", fixture.LevelDocDerived))
}

func TestHasSafeResponse_不影响Coverage判定(t *testing.T) {
	reg := registryWith(t, map[string]string{
		"1.json": fx("s.noul.safe", "system_one", "noul", "safe_response", "verified", "doc-derived", true),
	})
	assert.False(t, reg.Coverage("system_one", "noul", fixture.LevelDocDerived).Covered, "safe_response 不参与覆盖判定")
}
