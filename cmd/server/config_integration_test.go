//go:build integration

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

// cliEnv 返回指向一个已迁移的临时数据库的环境变量，以及直连该库的仓库。
func cliEnv(t *testing.T) (map[string]string, *store.ConfigStore) {
	t.Helper()
	dsn := storetest.NewDatabaseURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := store.Open(ctx, store.Config{DatabaseURL: dsn, MaxConns: storetest.MaxConns})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, store.MigrateUp(ctx, s))
	return map[string]string{"DELENS_DATABASE_URL": dsn}, store.NewConfigStore(s)
}

func TestConfigImport_导入后可从数据库读出并可再导出(t *testing.T) {
	env, cfg := cliEnv(t)
	p := writeTemp(t, "ok.json", validConfigJSON)

	_, stderr, err := runCLI(t, env, "config", "import", p)
	require.NoError(t, err)
	assert.Contains(t, stderr, "导入完成")

	st, err := cfg.Load(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.Version)
	assert.Len(t, st.Config.Rules, 2)
	assert.Len(t, st.Config.Categories, 1)
	assert.Len(t, st.Config.Profiles, 1)

	// 导出到标准输出与到文件内容一致，且可被再次导入（往返）。
	stdout, _, err := runCLI(t, env, "config", "export")
	require.NoError(t, err)
	out := filepath.Join(t.TempDir(), "export.json")
	_, _, err = runCLI(t, env, "config", "export", "--output", out)
	require.NoError(t, err)
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, stdout, string(data))

	doc, problems := store.ParseConfigFile(data)
	require.Empty(t, problems)
	assert.Equal(t, st.Config, doc.Set)

	_, stderr, err = runCLI(t, env, "config", "import", out)
	require.NoError(t, err)
	assert.Contains(t, stderr, "新增或修改 0")
}

func TestConfigImport_部分非法时整体拒绝且数据库不变(t *testing.T) {
	env, cfg := cliEnv(t)
	good := writeTemp(t, "ok.json", validConfigJSON)
	_, _, err := runCLI(t, env, "config", "import", good)
	require.NoError(t, err)
	before, err := cfg.Export(context.Background())
	require.NoError(t, err)

	// 一条合法的新规则 + 一个非法分类：全部不写入，并列出问题。
	bad := writeTemp(t, "bad.json", `{
  "rules": [{"id": "kw-new", "kind": "keyword", "pattern": "新词", "enabled": true}],
  "categories": [{"code": "topic_class", "name": "n", "criteria": "", "enabled": true, "inject": true, "degrade": "open", "kind": "binary"}]
}`)
	_, stderr, err := runCLI(t, env, "config", "import", "--prune", bad)
	require.Error(t, err)
	assert.Contains(t, stderr, "category_criteria_empty")

	after, err := cfg.Export(context.Background())
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestConfigImport_默认合并不删除_prune整体替换出现的节(t *testing.T) {
	env, cfg := cliEnv(t)
	_, _, err := runCLI(t, env, "config", "import", writeTemp(t, "ok.json", validConfigJSON))
	require.NoError(t, err)

	// 只含一条新规则：默认合并，原有规则与分类、档案都保留。
	one := writeTemp(t, "one.json", `{"rules": [{"id": "kw-new", "kind": "keyword", "pattern": "新词", "enabled": true}]}`)
	_, _, err = runCLI(t, env, "config", "import", one)
	require.NoError(t, err)
	st, err := cfg.Load(context.Background())
	require.NoError(t, err)
	assert.Len(t, st.Config.Rules, 3)
	assert.Len(t, st.Config.Categories, 1)

	// --prune：出现的节（rules）被整体替换；缺失的节（categories、profiles）不受影响。
	_, stderr, err := runCLI(t, env, "config", "import", "--prune", one)
	require.NoError(t, err)
	assert.Contains(t, stderr, "删除 2")
	st, err = cfg.Load(context.Background())
	require.NoError(t, err)
	require.Len(t, st.Config.Rules, 1)
	assert.Equal(t, "kw-new", st.Config.Rules[0].ID)
	assert.Len(t, st.Config.Categories, 1)
	assert.Len(t, st.Config.Profiles, 1)

	// 显式空数组 + --prune：清空该节。
	empty := writeTemp(t, "empty.json", `{"categories": []}`)
	_, _, err = runCLI(t, env, "config", "import", "--prune", empty)
	require.NoError(t, err)
	st, err = cfg.Load(context.Background())
	require.NoError(t, err)
	assert.Empty(t, st.Config.Categories)
	assert.Len(t, st.Config.Rules, 1)
}

func TestConfigImport_dry_run不写入数据库(t *testing.T) {
	env, cfg := cliEnv(t)
	_, _, err := runCLI(t, env, "config", "import", "--dry-run", writeTemp(t, "ok.json", validConfigJSON))
	require.NoError(t, err)
	st, err := cfg.Load(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.Version)
	assert.Empty(t, st.Config.Rules)
}

func TestConfigImport_数据库未迁移时自动迁移并完成导入(t *testing.T) {
	// 启动即迁移同样适用于 config 子命令：空库上导入不再需要先手动执行 migrate。
	dsn := storetest.NewDatabaseURL(t)
	_, stderr, err := runCLI(t, map[string]string{"DELENS_DATABASE_URL": dsn}, "config", "import", writeTemp(t, "ok.json", validConfigJSON))
	require.NoError(t, err)
	assert.Contains(t, stderr, "导入完成")
}
