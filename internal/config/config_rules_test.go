package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/config"
)

func TestLoad_规则对账间隔默认值与覆盖(t *testing.T) {
	cfg, err := config.Load(map[string]string{}, nil)
	require.NoError(t, err)
	assert.Equal(t, time.Minute, cfg.RulesReconcileInterval)

	cfg, err = config.Load(map[string]string{"DELENS_RULES_RECONCILE_INTERVAL": "5m"}, nil)
	require.NoError(t, err)
	assert.Equal(t, 5*time.Minute, cfg.RulesReconcileInterval)
	assert.Empty(t, cfg.Warnings, "该配置项已登记，不应被当作未知键")
}

func TestLoad_规则对账间隔非法时失败并说明(t *testing.T) {
	_, err := config.Load(map[string]string{"DELENS_RULES_RECONCILE_INTERVAL": "0s"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_RULES_RECONCILE_INTERVAL")

	_, err = config.Load(map[string]string{"DELENS_RULES_RECONCILE_INTERVAL": "很久"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DELENS_RULES_RECONCILE_INTERVAL")
}
