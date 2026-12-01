package store

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
)

// ErrInvalidInjectionMode 表示全局注入模式取值非法。
var ErrInvalidInjectionMode = errors.New("全局注入模式非法：只能是 append 或 replace")

// SettingsStore 管理网关级全局热更新配置（如全局自定义分类映射模式）。
type SettingsStore struct {
	s *Store
}

// NewSettingsStore 返回基于 s 的全局配置仓库。
func NewSettingsStore(s *Store) *SettingsStore {
	return &SettingsStore{s: s}
}

// GetInjectionMode 读取当前全局自定义分类映射模式（未配置时默认 append）。
func (ss *SettingsStore) GetInjectionMode(ctx context.Context) (domain.InjectionMode, error) {
	return loadInjectionMode(ss.s.DB.WithContext(ctx))
}

// SetInjectionMode 校验并更新全局注入模式：在同一事务内递增配置集版本并发出热更新通知。
func (ss *SettingsStore) SetInjectionMode(ctx context.Context, mode domain.InjectionMode) (int64, error) {
	if !domain.ValidInjectionMode(mode) {
		return 0, fmt.Errorf("%w：%q", ErrInvalidInjectionMode, mode)
	}
	var version int64
	err := ss.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		if err := saveInjectionMode(tx, mode, version); err != nil {
			return err
		}
		if err := notifyChange(tx, settingsChangeScope, version); err != nil {
			return fmt.Errorf("发出全局配置变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// GetCaptureTriggeredPayload 读取全局“命中分类阈值时留存完整请求内容”开关（默认 false）。
func (ss *SettingsStore) GetCaptureTriggeredPayload(ctx context.Context) (bool, error) {
	return loadCaptureTriggeredPayload(ss.s.DB.WithContext(ctx))
}

// SetCaptureTriggeredPayload 更新“命中分类阈值时留存完整请求内容”开关并原子热更新快照。
func (ss *SettingsStore) SetCaptureTriggeredPayload(ctx context.Context, enabled bool) (int64, error) {
	var version int64
	err := ss.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		res := tx.Exec(`
			INSERT INTO gateway_settings (id, capture_triggered_payload, version, updated_at)
			VALUES (1, ?, ?, now())
			ON CONFLICT (id) DO UPDATE SET
				capture_triggered_payload = EXCLUDED.capture_triggered_payload,
				version = EXCLUDED.version,
				updated_at = now()`,
			enabled, version)
		if res.Error != nil {
			return fmt.Errorf("写入触发载荷留存开关失败：%w", res.Error)
		}
		if err := notifyChange(tx, settingsChangeScope, version); err != nil {
			return fmt.Errorf("发出全局配置变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

func loadCaptureTriggeredPayload(tx *gorm.DB) (bool, error) {
	var enabled bool
	res := tx.Raw(`SELECT capture_triggered_payload FROM gateway_settings WHERE id = 1`).Scan(&enabled)
	if res.Error != nil {
		return false, fmt.Errorf("读取触发载荷留存开关失败：%w", res.Error)
	}
	return enabled, nil
}

func loadInjectionMode(tx *gorm.DB) (domain.InjectionMode, error) {
	var raw string
	res := tx.Raw(`SELECT injection_mode FROM gateway_settings WHERE id = 1`).Scan(&raw)
	if res.Error != nil {
		return "", fmt.Errorf("读取全局注入模式失败：%w", res.Error)
	}
	mode := domain.InjectionMode(raw)
	if !domain.ValidInjectionMode(mode) {
		return domain.InjectionModeAppend, nil
	}
	return mode, nil
}

func saveInjectionMode(tx *gorm.DB, mode domain.InjectionMode, version int64) error {
	res := tx.Exec(`
		INSERT INTO gateway_settings (id, injection_mode, version, updated_at)
		VALUES (1, ?, ?, now())
		ON CONFLICT (id) DO UPDATE SET
			injection_mode = EXCLUDED.injection_mode,
			version = EXCLUDED.version,
			updated_at = now()`,
		string(mode), version)
	if res.Error != nil {
		return fmt.Errorf("写入全局注入模式失败：%w", res.Error)
	}
	return nil
}
