package store

import (
	"context"
	"errors"
	"fmt"
	"math"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
)

// ErrInvalidInjectionMode 表示全局注入模式取值非法。
var ErrInvalidInjectionMode = errors.New("全局注入模式非法：只能是 append、replace 或 full_replace")

// ErrInvalidSampleRate 表示盲测采样率取值非法。
var ErrInvalidSampleRate = errors.New("盲测采样率非法：必须是 0 到 1 之间的有限数字")

// ErrInvalidRetentionDays 表示审计保留天数取值非法。
var ErrInvalidRetentionDays = errors.New("审计保留天数非法：必须是 0 到 3650 之间的整数")

const (
	// DefaultRetentionLongDays 是长期审计事件（及触发载荷）的默认保留天数。
	DefaultRetentionLongDays = 180
	// DefaultRetentionShortDays 是短期审计事件的默认保留天数。
	DefaultRetentionShortDays = 3
	// MaxRetentionDays 是审计保留天数的上限（10 年）。
	MaxRetentionDays = 3650
)

// ValidRetentionDays 报告 days 是否为合法的审计保留天数（0 表示禁用自动清理）。
func ValidRetentionDays(days int) bool {
	return days >= 0 && days <= MaxRetentionDays
}

// AuditSettings 表示全局审计留存与分层清理配置。
type AuditSettings struct {
	CaptureTriggeredPayload bool `json:"capture_triggered_payload"`
	RetentionLongDays       int  `json:"retention_long_days"`
	RetentionShortDays      int  `json:"retention_short_days"`
}

// ValidSampleRate 报告 rate 是否为合法的采样率（[0, 1] 之间的有限浮点数）。
func ValidSampleRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= 0 && rate <= 1
}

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
	return ss.updateSetting(ctx, func(tx *gorm.DB, version int64) error {
		return saveInjectionMode(tx, mode, version)
	})
}

// GetCaptureTriggeredPayload 读取全局“命中分类阈值时留存完整请求内容”开关（默认 false）。
func (ss *SettingsStore) GetCaptureTriggeredPayload(ctx context.Context) (bool, error) {
	return loadCaptureTriggeredPayload(ss.s.DB.WithContext(ctx))
}

// SetCaptureTriggeredPayload 更新“命中分类阈值时留存完整请求内容”开关并原子热更新快照。
func (ss *SettingsStore) SetCaptureTriggeredPayload(ctx context.Context, enabled bool) (int64, error) {
	return ss.updateSetting(ctx, func(tx *gorm.DB, version int64) error {
		return saveCaptureTriggeredPayload(tx, enabled, version)
	})
}

// GetAuditSettings 读取全局审计留存配置（触发载荷开关及长/短期保留天数）。
func (ss *SettingsStore) GetAuditSettings(ctx context.Context) (AuditSettings, error) {
	return loadAuditSettings(ss.s.DB.WithContext(ctx))
}

// SetAuditSettings 校验并原子更新全局审计留存配置，同时发出配置热更新通知。
func (ss *SettingsStore) SetAuditSettings(ctx context.Context, cfg AuditSettings) (int64, error) {
	if !ValidRetentionDays(cfg.RetentionLongDays) {
		return 0, fmt.Errorf("%w：long=%d", ErrInvalidRetentionDays, cfg.RetentionLongDays)
	}
	if !ValidRetentionDays(cfg.RetentionShortDays) {
		return 0, fmt.Errorf("%w：short=%d", ErrInvalidRetentionDays, cfg.RetentionShortDays)
	}
	return ss.updateSetting(ctx, func(tx *gorm.DB, version int64) error {
		return saveAuditSettings(tx, cfg, version)
	})
}

// GetBlindSampleRate 读取全局盲测采样率（0~1，默认 0 表示关闭）。
func (ss *SettingsStore) GetBlindSampleRate(ctx context.Context) (float64, error) {
	return loadBlindSampleRate(ss.s.DB.WithContext(ctx))
}

// SetBlindSampleRate 校验并更新全局盲测采样率，在同一事务内递增版本并发出热更新通知。
func (ss *SettingsStore) SetBlindSampleRate(ctx context.Context, rate float64) (int64, error) {
	if !ValidSampleRate(rate) {
		return 0, fmt.Errorf("%w：%v", ErrInvalidSampleRate, rate)
	}
	return ss.updateSetting(ctx, func(tx *gorm.DB, version int64) error {
		return saveBlindSampleRate(tx, rate, version)
	})
}

func (ss *SettingsStore) updateSetting(ctx context.Context, save func(tx *gorm.DB, version int64) error) (int64, error) {
	var version int64
	err := ss.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		if err := save(tx, version); err != nil {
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

func saveCaptureTriggeredPayload(tx *gorm.DB, enabled bool, version int64) error {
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
	return nil
}

func loadBlindSampleRate(tx *gorm.DB) (float64, error) {
	var rate float64
	res := tx.Raw(`SELECT blind_sample_rate FROM gateway_settings WHERE id = 1`).Scan(&rate)
	if res.Error != nil {
		return 0, fmt.Errorf("读取盲测采样率失败：%w", res.Error)
	}
	if !ValidSampleRate(rate) {
		return 0, nil
	}
	return rate, nil
}

func saveBlindSampleRate(tx *gorm.DB, rate float64, version int64) error {
	res := tx.Exec(`
		INSERT INTO gateway_settings (id, blind_sample_rate, version, updated_at)
		VALUES (1, ?, ?, now())
		ON CONFLICT (id) DO UPDATE SET
			blind_sample_rate = EXCLUDED.blind_sample_rate,
			version = EXCLUDED.version,
			updated_at = now()`,
		rate, version)
	if res.Error != nil {
		return fmt.Errorf("写入盲测采样率失败：%w", res.Error)
	}
	return nil
}

func loadCaptureTriggeredPayload(tx *gorm.DB) (bool, error) {
	var enabled bool
	res := tx.Raw(`SELECT capture_triggered_payload FROM gateway_settings WHERE id = 1`).Scan(&enabled)
	if res.Error != nil {
		return false, fmt.Errorf("读取触发载荷留存开关失败：%w", res.Error)
	}
	return enabled, nil
}

type auditSettingsRow struct {
	CaptureTriggeredPayload bool `gorm:"column:capture_triggered_payload"`
	RetentionLongDays       int  `gorm:"column:retention_long_days"`
	RetentionShortDays      int  `gorm:"column:retention_short_days"`
}

func loadAuditSettings(tx *gorm.DB) (AuditSettings, error) {
	var rows []auditSettingsRow
	res := tx.Raw(`
		SELECT capture_triggered_payload, retention_long_days, retention_short_days
		FROM gateway_settings
		WHERE id = 1`).Scan(&rows)
	if res.Error != nil {
		return AuditSettings{}, fmt.Errorf("读取审计保留配置失败：%w", res.Error)
	}
	if len(rows) == 0 {
		return AuditSettings{
			CaptureTriggeredPayload: false,
			RetentionLongDays:       DefaultRetentionLongDays,
			RetentionShortDays:      DefaultRetentionShortDays,
		}, nil
	}
	return AuditSettings{
		CaptureTriggeredPayload: rows[0].CaptureTriggeredPayload,
		RetentionLongDays:       rows[0].RetentionLongDays,
		RetentionShortDays:      rows[0].RetentionShortDays,
	}, nil
}

func saveAuditSettings(tx *gorm.DB, cfg AuditSettings, version int64) error {
	res := tx.Exec(`
		INSERT INTO gateway_settings (id, capture_triggered_payload, retention_long_days, retention_short_days, version, updated_at)
		VALUES (1, ?, ?, ?, ?, now())
		ON CONFLICT (id) DO UPDATE SET
			capture_triggered_payload = EXCLUDED.capture_triggered_payload,
			retention_long_days = EXCLUDED.retention_long_days,
			retention_short_days = EXCLUDED.retention_short_days,
			version = EXCLUDED.version,
			updated_at = now()`,
		cfg.CaptureTriggeredPayload, cfg.RetentionLongDays, cfg.RetentionShortDays, version)
	if res.Error != nil {
		return fmt.Errorf("写入审计保留配置失败：%w", res.Error)
	}
	return nil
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
