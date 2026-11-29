package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

// APIKey 是调用方 API Key 的存储层视图：元数据加密文。
// 它绝不包含密钥明文或哈希；KeyEncrypted 是 secrets.Cipher 格式的密文，
// 仅服务端可解密，绝不序列化给 API 消费方（json:"-"）。
// 需要明文的管理接口由 adminapi 解密后以 key 字段单独返回（设计见 ADR-0009 与阶段 4 统一）。
type APIKey struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	Status       string     `json:"status"`
	CreatedBy    *int64     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	DisabledAt   *time.Time `json:"disabled_at"`
	KeyEncrypted []byte     `json:"-"` // AES-256-GCM 密文（secrets.Cipher 格式），仅服务端使用
}

const (
	// APIKeyActive 表示密钥可用。
	APIKeyActive = "active"
	// APIKeyDisabled 表示密钥已被禁用，鉴权拒绝。
	APIKeyDisabled = "disabled"
)

// ErrAPIKeyNotFound 表示目标密钥不存在。
var ErrAPIKeyNotFound = errors.New("API 密钥不存在")

type apiKeyRow struct {
	ID           int64      `gorm:"column:id"`
	KeyHash      []byte     `gorm:"column:key_hash"`
	KeyEncrypted []byte     `gorm:"column:key_encrypted"`
	Name         string     `gorm:"column:name"`
	Status       string     `gorm:"column:status"`
	CreatedBy    *int64     `gorm:"column:created_by"`
	CreatedAt    time.Time  `gorm:"column:created_at"`
	DisabledAt   *time.Time `gorm:"column:disabled_at"`
}

const apiKeyColumns = `id, key_hash, key_encrypted, name, status, created_by, created_at, disabled_at`

func (r apiKeyRow) view() APIKey {
	return APIKey{
		ID: r.ID, Name: r.Name, Status: r.Status,
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, DisabledAt: r.DisabledAt,
		KeyEncrypted: r.KeyEncrypted,
	}
}

// APIKeyStore 管理调用方 API Key 的生命周期（首版：签发、列表、禁用）。
type APIKeyStore struct {
	s *Store
}

// NewAPIKeyStore 返回基于 s 的密钥仓库。
func NewAPIKeyStore(s *Store) *APIKeyStore {
	return &APIKeyStore{s: s}
}

// bytea 把 []byte 作为单个 bytea 参数传给 GORM：裸 []byte 在多参数的 Exec/Raw 中会被展开成表达式列表。
type bytea []byte

func (b bytea) Value() (driver.Value, error) { return []byte(b), nil }

// Create 持久化一个密钥（存哈希和加密密钥），返回其元数据。keyHash 是明文密钥的 SHA-256，keyEncrypted 是用 APP_KEY 加密的密钥。
func (k *APIKeyStore) Create(ctx context.Context, keyHash []byte, keyEncrypted []byte, name string, createdBy int64) (APIKey, error) {
	var row apiKeyRow
	var by any
	if createdBy > 0 {
		by = createdBy
	}
	err := k.s.DB.WithContext(ctx).Raw(
		`INSERT INTO api_keys (key_hash, key_encrypted, name, status, created_by) VALUES (?, ?, ?, 'active', ?) RETURNING `+apiKeyColumns,
		bytea(keyHash), bytea(keyEncrypted), name, by,
	).Scan(&row).Error
	if err != nil {
		return APIKey{}, fmt.Errorf("创建 API 密钥失败：%w", err)
	}
	return row.view(), nil
}

// List 按创建顺序返回全部密钥元数据。
func (k *APIKeyStore) List(ctx context.Context) ([]APIKey, error) {
	rows := []apiKeyRow{}
	if err := k.s.DB.WithContext(ctx).Raw(`SELECT ` + apiKeyColumns + ` FROM api_keys ORDER BY id`).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取 API 密钥列表失败：%w", err)
	}
	out := make([]APIKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.view())
	}
	return out, nil
}

// Disable 禁用密钥。已禁用时幂等；不存在时返回 ErrAPIKeyNotFound。
func (k *APIKeyStore) Disable(ctx context.Context, id int64) (APIKey, error) {
	var row apiKeyRow
	q := k.s.DB.WithContext(ctx).Raw(
		`UPDATE api_keys SET status = 'disabled', disabled_at = coalesce(disabled_at, now())
		 WHERE id = ? RETURNING `+apiKeyColumns, id,
	).Scan(&row)
	if q.Error != nil {
		return APIKey{}, fmt.Errorf("禁用 API 密钥失败：%w", q.Error)
	}
	if q.RowsAffected == 0 {
		return APIKey{}, ErrAPIKeyNotFound
	}
	return row.view(), nil
}

// Enable 重新启用密钥。已启用时幂等；不存在时返回 ErrAPIKeyNotFound。
func (k *APIKeyStore) Enable(ctx context.Context, id int64) (APIKey, error) {
	var row apiKeyRow
	q := k.s.DB.WithContext(ctx).Raw(
		`UPDATE api_keys SET status = 'active', disabled_at = NULL
		 WHERE id = ? RETURNING `+apiKeyColumns, id,
	).Scan(&row)
	if q.Error != nil {
		return APIKey{}, fmt.Errorf("启用 API 密钥失败：%w", q.Error)
	}
	if q.RowsAffected == 0 {
		return APIKey{}, ErrAPIKeyNotFound
	}
	return row.view(), nil
}

// Delete 永久删除密钥。不存在时返回 ErrAPIKeyNotFound。
func (k *APIKeyStore) Delete(ctx context.Context, id int64) error {
	q := k.s.DB.WithContext(ctx).Exec(`DELETE FROM api_keys WHERE id = ?`, id)
	if q.Error != nil {
		return fmt.Errorf("删除 API 密钥失败：%w", q.Error)
	}
	if q.RowsAffected == 0 {
		return ErrAPIKeyNotFound
	}
	return nil
}

// Authenticate 按密钥哈希查找处于 active 状态的密钥。找到返回 true。
// 该查询位于决策请求热路径：按 key_hash 的唯一索引点查，不做全表扫描。
func (k *APIKeyStore) Authenticate(ctx context.Context, keyHash []byte) (bool, error) {
	var exists bool
	err := k.s.DB.WithContext(ctx).Raw(
		`SELECT EXISTS (SELECT 1 FROM api_keys WHERE key_hash = ? AND status = 'active')`, bytea(keyHash),
	).Scan(&exists).Error
	if err != nil {
		return false, fmt.Errorf("校验 API 密钥失败：%w", err)
	}
	return exists, nil
}

// 加解密不属于本包：API Key 的密文格式与密钥管理由 adminapi 经 internal/secrets 统一处理（阶段 2 加密归一）。
