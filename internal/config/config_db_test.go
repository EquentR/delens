package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/config"
)

func TestLoad_数据库配置默认值(t *testing.T) {
	cfg, err := config.Load(map[string]string{}, nil)
	require.NoError(t, err)
	assert.Equal(t, "", cfg.DatabaseURL)
	assert.Equal(t, 10, cfg.DBMaxConns)
	assert.Equal(t, 20, cfg.DBConnBudget)
}

func TestLoad_数据库配置覆盖(t *testing.T) {
	cfg, err := config.Load(map[string]string{
		"DELENS_DATABASE_URL":   "postgres://u:p@localhost:5432/delens?sslmode=disable",
		"DELENS_DB_MAX_CONNS":   "5",
		"DELENS_DB_CONN_BUDGET": "6",
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "postgres://u:p@localhost:5432/delens?sslmode=disable", cfg.DatabaseURL)
	assert.Equal(t, 5, cfg.DBMaxConns)
	assert.Equal(t, 6, cfg.DBConnBudget)
}

func TestLoad_连接预算超限时失败并说明(t *testing.T) {
	// GORM 池 + 监听专用连接（1）必须不超过预算。
	_, err := config.Load(map[string]string{
		"DELENS_DB_MAX_CONNS":   "10",
		"DELENS_DB_CONN_BUDGET": "10",
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_DB_CONN_BUDGET")
	assert.Contains(t, err.Error(), "监听")

	// 恰好等于预算：通过。
	_, err = config.Load(map[string]string{
		"DELENS_DB_MAX_CONNS":   "9",
		"DELENS_DB_CONN_BUDGET": "10",
	}, nil)
	require.NoError(t, err)
}

func TestLoad_数据库配置非法值(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"URL协议错误", map[string]string{"DELENS_DATABASE_URL": "mysql://x"}, "DELENS_DATABASE_URL"},
		{"URL无法解析", map[string]string{"DELENS_DATABASE_URL": "postgres://%zz"}, "DELENS_DATABASE_URL"},
		{"最大连接非正数", map[string]string{"DELENS_DB_MAX_CONNS": "0"}, "DELENS_DB_MAX_CONNS"},
		{"最大连接非数字", map[string]string{"DELENS_DB_MAX_CONNS": "many"}, "DELENS_DB_MAX_CONNS"},
		{"预算非正数", map[string]string{"DELENS_DB_CONN_BUDGET": "-1"}, "DELENS_DB_CONN_BUDGET"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Load(tc.env, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestLoad_错误信息不回显数据库URL中的密码(t *testing.T) {
	_, err := config.Load(map[string]string{"DELENS_DATABASE_URL": "mysql://user:SENTINEL-RAW-7f3a@host/db"}, nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "SENTINEL-RAW-7f3a")
}
