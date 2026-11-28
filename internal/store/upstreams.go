package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
)

// upstreamAAD 是上游配置加密 AAD（ADR-0009）：delens/upstream/<protocol>/v<key_version>。
func upstreamAAD(protocol string, keyVersion int) string {
	return "delens/upstream/" + protocol + "/v" + strconv.Itoa(keyVersion)
}

// UpstreamConfig 是一个协议的上游配置元数据视图。绝不包含凭证明文或密文。
type UpstreamConfig struct {
	Protocol      string    `json:"protocol"`
	BaseURL       string    `json:"base_url"`
	TimeoutMS     int       `json:"timeout_ms"`
	DefaultModel  string    `json:"default_model"`
	HasCredential bool      `json:"has_credential"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Cipher 是上游凭证加解密原语（internal/secrets.Cipher 的最小接口）。
type Cipher interface {
	Encrypt(aad string, plaintext []byte) ([]byte, error)
	Decrypt(aad string, ciphertext []byte) ([]byte, error)
}

// UpstreamStore 管理 upstream_configs 表。凭证只在写入与读取生效端点时短暂解密，
// 元数据视图永不携带凭证。
type UpstreamStore struct {
	s          *Store
	cipher     Cipher
	keyVersion int
}

// NewUpstreamStore 返回上游配置仓库。cipher 为 nil 时无法写入或读取凭证（仅元数据可读）。
func NewUpstreamStore(s *Store, cipher Cipher) *UpstreamStore {
	return &UpstreamStore{s: s, cipher: cipher, keyVersion: 1}
}

type upstreamRow struct {
	Protocol     string    `gorm:"column:protocol"`
	BaseURL      string    `gorm:"column:base_url"`
	TimeoutMS    int       `gorm:"column:timeout_ms"`
	DefaultModel string    `gorm:"column:default_model"`
	Credential   []byte    `gorm:"column:credential_ciphertext"`
	KeyVersion   int       `gorm:"column:key_version"`
	UpdatedAt    time.Time `gorm:"column:updated_at"`
}

func (r upstreamRow) view() UpstreamConfig {
	return UpstreamConfig{
		Protocol: r.Protocol, BaseURL: r.BaseURL, TimeoutMS: r.TimeoutMS, DefaultModel: r.DefaultModel,
		HasCredential: len(r.Credential) > 0, UpdatedAt: r.UpdatedAt,
	}
}

// ErrUpstreamNotConfigured 表示该协议尚无数据库配置行。
var ErrUpstreamNotConfigured = errors.New("该协议尚未配置上游")

const upstreamColumns = `protocol, base_url, timeout_ms, default_model, credential_ciphertext, key_version, updated_at`

// Get 返回协议的元数据视图（不含凭证）。无配置行时返回 ErrUpstreamNotConfigured。
func (u *UpstreamStore) Get(ctx context.Context, protocol domain.Protocol) (UpstreamConfig, error) {
	row, err := u.row(ctx, protocol)
	if err != nil {
		return UpstreamConfig{}, err
	}
	return row.view(), nil
}

func (u *UpstreamStore) row(ctx context.Context, protocol domain.Protocol) (upstreamRow, error) {
	return u.rowTx(u.s.DB.WithContext(ctx), protocol)
}

func (u *UpstreamStore) rowTx(db *gorm.DB, protocol domain.Protocol) (upstreamRow, error) {
	var row upstreamRow
	q := db.Raw(`SELECT `+upstreamColumns+` FROM upstream_configs WHERE protocol = ?`, string(protocol)).Scan(&row)
	if q.Error != nil {
		return upstreamRow{}, fmt.Errorf("读取上游配置失败：%w", q.Error)
	}
	if q.RowsAffected == 0 {
		return upstreamRow{}, ErrUpstreamNotConfigured
	}
	return row, nil
}

// List 返回全部已有配置行的元数据视图。
func (u *UpstreamStore) List(ctx context.Context) ([]UpstreamConfig, error) {
	rows := []upstreamRow{}
	if err := u.s.DB.WithContext(ctx).Raw(
		`SELECT ` + upstreamColumns + ` FROM upstream_configs ORDER BY protocol`,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取上游配置列表失败：%w", err)
	}
	out := make([]UpstreamConfig, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.view())
	}
	return out, nil
}

// UpsertInput 是一次上游配置写入。Credential 语义：
//   - nil：保留既有凭证（无既有行则为无凭证）
//   - 指向空字符串：清除凭证
//   - 指向非空字符串：加密替换凭证
type UpsertInput struct {
	BaseURL      string
	TimeoutMS    int
	DefaultModel string
	Credential   *string
}

// EffectiveEndpoint 是解密后的生效端点。Credential 是明文凭证，调用方不得记录或回显。
type EffectiveEndpoint struct {
	BaseURL      string
	TimeoutMS    int
	DefaultModel string
	Credential   string
}

// Effective 返回协议解密后的生效端点。无配置行返回 ErrUpstreamNotConfigured；
// 无凭证时 Credential 为空字符串。
func (u *UpstreamStore) Effective(ctx context.Context, protocol domain.Protocol) (EffectiveEndpoint, error) {
	row, err := u.row(ctx, protocol)
	if err != nil {
		return EffectiveEndpoint{}, err
	}
	out := EffectiveEndpoint{BaseURL: row.BaseURL, TimeoutMS: row.TimeoutMS, DefaultModel: row.DefaultModel}
	if len(row.Credential) > 0 {
		if u.cipher == nil {
			return EffectiveEndpoint{}, errors.New("缺少应用密钥，无法解密上游凭证")
		}
		pt, err := u.cipher.Decrypt(upstreamAAD(string(protocol), row.KeyVersion), row.Credential)
		if err != nil {
			return EffectiveEndpoint{}, err
		}
		out.Credential = string(pt)
	}
	return out, nil
}

// Upsert 写入或更新协议配置，并在同一事务内发出变更通知（复用 delens_rules 通道与
// 版本计数，使热更新监听器触发全量重载，从而带动上游配置刷新）。凭证按 UpsertInput 语义处理。
func (u *UpstreamStore) Upsert(ctx context.Context, protocol domain.Protocol, in UpsertInput) error {
	var newCiphertext []byte
	if in.Credential != nil && *in.Credential != "" {
		if u.cipher == nil {
			return errors.New("缺少应用密钥，无法写入上游凭证")
		}
		ct, err := u.cipher.Encrypt(upstreamAAD(string(protocol), u.keyVersion), []byte(*in.Credential))
		if err != nil {
			return fmt.Errorf("加密上游凭证失败：%w", err)
		}
		newCiphertext = ct
	}

	return u.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}

		var existing upstreamRow
		q := tx.Raw(`SELECT `+upstreamColumns+` FROM upstream_configs WHERE protocol = ?`, string(protocol)).Scan(&existing)
		if q.Error != nil {
			return fmt.Errorf("读取上游配置失败：%w", q.Error)
		}

		ciphertext := existing.Credential
		keyVersion := existing.KeyVersion
		if in.Credential != nil {
			if *in.Credential == "" {
				ciphertext = nil
			} else {
				ciphertext = newCiphertext
				keyVersion = u.keyVersion
			}
		}

		if q.RowsAffected == 0 {
			err = tx.Exec(
				`INSERT INTO upstream_configs (protocol, base_url, timeout_ms, default_model, credential_ciphertext, key_version)
				 VALUES (?, ?, ?, ?, ?, ?)`,
				string(protocol), in.BaseURL, in.TimeoutMS, in.DefaultModel, ciphertext, keyVersion,
			).Error
		} else {
			err = tx.Exec(
				`UPDATE upstream_configs SET base_url = ?, timeout_ms = ?, default_model = ?, credential_ciphertext = ?,
				 key_version = ?, updated_at = now() WHERE protocol = ?`,
				in.BaseURL, in.TimeoutMS, in.DefaultModel, ciphertext, keyVersion, string(protocol),
			).Error
		}
		if err != nil {
			return fmt.Errorf("写入上游配置失败：%w", err)
		}
		if err := notifyChange(tx, upstreamChangeScope, version); err != nil {
			return fmt.Errorf("发出上游配置变更通知失败：%w", err)
		}
		return nil
	})
}
