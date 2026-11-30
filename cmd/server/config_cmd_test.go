package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 占位数据，不含任何真实凭证。与 internal/store/configfile_test.go 中的示例一致；
// 这里是 CLI 层面的独立副本，用于端到端验证命令行行为。
const validConfigJSON = `{
  "schema_version": 1,
  "rules": [
    {"id": "allow-1", "kind": "allow", "pattern": "安全词", "enabled": true},
    {"id": "kw-1", "kind": "keyword", "pattern": "攻击", "enabled": true, "category_code": "fraud_risk", "priority": 5}
  ],
  "categories": [
    {
      "code": "fraud_risk",
      "name": "欺诈风险",
      "criteria": "判断内容是否涉及欺诈",
      "enabled": true,
      "priority": 10,
      "degrade": "close",
      "kind": "binary",
      "question": {},
      "backfill": {
        "trigger": {"min_probability": 0.8},
        "target": {"id": "caller_q1"},
        "high_risk": {"probability": 1},
        "safe": {"probability": 0}
      }
    }
  ],
  "profiles": [
    {"protocol": "systemone", "question_id": "caller_q1", "source_type": "noul", "kind": "binary", "safe": {"probability": 0.02}}
  ]
}`

// runCLI 运行一个子命令并返回 stdout、stderr 与错误。
func runCLI(t *testing.T, env map[string]string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err = run(context.Background(), args, env, &out, &errOut)
	return out.String(), errOut.String(), err
}

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

func TestConfig_缺少动作或动作未知时报错(t *testing.T) {
	_, _, err := runCLI(t, nil, "config")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "import")
	assert.Contains(t, err.Error(), "export")

	_, _, err = runCLI(t, nil, "config", "sync")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sync")
}

func TestConfigImport_参数错误(t *testing.T) {
	_, _, err := runCLI(t, nil, "config", "import")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "文件")

	_, _, err = runCLI(t, nil, "config", "import", "a.json", "b.json")
	require.Error(t, err)

	_, _, err = runCLI(t, nil, "config", "import", "--bogus", "a.json")
	require.Error(t, err)

	_, _, err = runCLI(t, nil, "config", "import", filepath.Join(t.TempDir(), "missing.json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "读取")
}

func TestConfigImport_文件非法时一次列出全部问题且不需要数据库(t *testing.T) {
	p := writeTemp(t, "bad.json", `{
  "oidc": {},
  "rules": [{"id": "re-bad", "kind": "regex", "pattern": "(", "enabled": true}],
  "categories": [{"code": "fraud_risk", "name": "n", "criteria": "c", "enabled": true, "degrade": "open", "kind": "binary", "api_key": "x"}]
}`)
	// 没有 DELENS_DATABASE_URL：文件问题先于数据库被报告。
	_, stderr, err := runCLI(t, nil, "config", "import", p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "未写入")
	assert.Contains(t, stderr, "oidc")
	assert.Contains(t, stderr, "categories[1].api_key")
}

func TestConfigImport_语义校验失败时列出全部问题(t *testing.T) {
	p := writeTemp(t, "semantic.json", `{
  "rules": [{"id": "re-bad", "kind": "regex", "pattern": "(", "enabled": true}],
  "categories": [{"code": "fraud_risk", "name": "n", "criteria": "", "enabled": true, "inject": true, "degrade": "open", "kind": "binary"}],
  "profiles": [{"protocol": "nope", "question_id": "q", "kind": "binary", "safe": {"probability": 0}}]
}`)
	_, stderr, err := runCLI(t, nil, "config", "import", p)
	require.Error(t, err)
	assert.Contains(t, stderr, "re-bad")
	assert.Contains(t, stderr, "category_criteria_empty")
	assert.Contains(t, stderr, "profile_protocol_invalid")
}

func TestConfigImport_dry_run只校验不连接数据库(t *testing.T) {
	p := writeTemp(t, "ok.json", validConfigJSON)
	_, stderr, err := runCLI(t, nil, "config", "import", "--dry-run", p)
	require.NoError(t, err)
	assert.Contains(t, stderr, "校验通过")
	assert.Contains(t, stderr, "未写入")

	// 标志位置不限：放在文件名之后同样有效。
	_, _, err = runCLI(t, nil, "config", "import", p, "--dry-run")
	assert.NoError(t, err)
}

func TestConfigImport_合法文件但未配置数据库时报错(t *testing.T) {
	p := writeTemp(t, "ok.json", validConfigJSON)
	_, _, err := runCLI(t, nil, "config", "import", p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_DATABASE_URL")
}

func TestConfigExport_未配置数据库时报错(t *testing.T) {
	_, _, err := runCLI(t, nil, "config", "export")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_DATABASE_URL")
}

func TestConfigImport_不接受OIDC环境变量(t *testing.T) {
	p := writeTemp(t, "ok.json", validConfigJSON)
	_, _, err := runCLI(t, map[string]string{"DELENS_OIDC_ISSUER": "https://x"}, "config", "import", p)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "OIDC"), "OIDC 配置不通过环境变量或导入入口提供（ADR-0003）")
}
