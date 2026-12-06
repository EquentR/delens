package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
)

// accountAAD 是多端点上游账号凭证加密 AAD（ADR-0009）：delens/upstream-account/<id>/v<key_version>。
func accountAAD(id int64, keyVersion int) string {
	return "delens/upstream-account/" + strconv.FormatInt(id, 10) + "/v" + strconv.Itoa(keyVersion)
}

// legacyUpstreamAAD 用于兼容解密从旧表 upstream_configs 迁移来的存量凭证密文。
func legacyUpstreamAAD(protocol string, keyVersion int) string {
	return "delens/upstream/" + protocol + "/v" + strconv.Itoa(keyVersion)
}

// UpstreamAccount 是一个上游账号的元数据视图。绝不包含凭证明文或密文。
type UpstreamAccount struct {
	ID            int64     `json:"id"`
	Protocol      string    `json:"protocol"`
	Name          string    `json:"name"`
	BaseURL       string    `json:"base_url"`
	TimeoutMS     int       `json:"timeout_ms"`
	Model         string    `json:"model"`
	Priority      int       `json:"priority"`
	Weight        int       `json:"weight"`
	Enabled       bool      `json:"enabled"`
	HasCredential bool      `json:"has_credential"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// UpstreamAccountInput 是新建或更新上游账号的输入参数。
// Credential 语义：nil 保留既有（创建时表示无凭证）、空串清除、非空加密替换。
type UpstreamAccountInput struct {
	Protocol   domain.Protocol
	Name       string
	BaseURL    string
	TimeoutMS  int
	Model      string
	Priority   int
	Weight     int
	Enabled    bool
	Credential *string
}

// EffectiveUpstreamAccount 是解密后的运行期生效账号（含明文 Credential，禁止日志或响应输出）。
type EffectiveUpstreamAccount struct {
	UpstreamAccount
	Credential string
}

// Cipher 是上游凭证加解密原语（internal/secrets.Cipher 的最小接口）。
type Cipher interface {
	Encrypt(aad string, plaintext []byte) ([]byte, error)
	Decrypt(aad string, ciphertext []byte) ([]byte, error)
}

var (
	// ErrUpstreamAccountNotFound 表示目标上游账号不存在。
	ErrUpstreamAccountNotFound = errors.New("上游账号不存在")
	// ErrUpstreamAccountNameExists 表示同一协议下账号名称重复。
	ErrUpstreamAccountNameExists = errors.New("同协议下已存在同名上游账号")
	// ErrUpstreamProtocolMismatch 表示尝试跨协议修改已有上游账号的协议归属。
	ErrUpstreamProtocolMismatch = errors.New("不允许跨协议修改上游账号")
)

func (u *UpstreamStore) requireCipherFor(cred *string) error {
	if cred != nil && *cred != "" && u.cipher == nil {
		return errors.New("缺少应用密钥，无法写入上游凭证")
	}
	return nil
}

func normalizeWeight(w int) int {
	if w <= 0 {
		return 1
	}
	return w
}

// UpstreamStore 管理 upstream_accounts 表，并发安全。
type UpstreamStore struct {
	s          *Store
	cipher     Cipher
	keyVersion int
}

// NewUpstreamStore 返回上游账号仓库。cipher 为 nil 时无法写入或读取凭证（仅元数据可读）。
func NewUpstreamStore(s *Store, cipher Cipher) *UpstreamStore {
	return &UpstreamStore{s: s, cipher: cipher, keyVersion: 1}
}

type upstreamAccountRow struct {
	ID                int64     `gorm:"column:id"`
	Protocol          string    `gorm:"column:protocol"`
	Name              string    `gorm:"column:name"`
	BaseURL           string    `gorm:"column:base_url"`
	TimeoutMS         int       `gorm:"column:timeout_ms"`
	Model             string    `gorm:"column:model"`
	Priority          int       `gorm:"column:priority"`
	Weight            int       `gorm:"column:weight"`
	Enabled           bool      `gorm:"column:enabled"`
	Credential        []byte    `gorm:"column:credential_ciphertext"`
	KeyVersion        int       `gorm:"column:key_version"`
	LegacyProtocolAAD bool      `gorm:"column:legacy_protocol_aad"`
	CreatedAt         time.Time `gorm:"column:created_at"`
	UpdatedAt         time.Time `gorm:"column:updated_at"`
}

func (r upstreamAccountRow) view() UpstreamAccount {
	return UpstreamAccount{
		ID:            r.ID,
		Protocol:      r.Protocol,
		Name:          r.Name,
		BaseURL:       r.BaseURL,
		TimeoutMS:     r.TimeoutMS,
		Model:         r.Model,
		Priority:      r.Priority,
		Weight:        r.Weight,
		Enabled:       r.Enabled,
		HasCredential: len(r.Credential) > 0,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}

const upstreamAccountColumns = `id, protocol, name, base_url, timeout_ms, model, priority, weight, enabled,
	credential_ciphertext, key_version, legacy_protocol_aad, created_at, updated_at`

func (u *UpstreamStore) decryptRow(r upstreamAccountRow) (EffectiveUpstreamAccount, error) {
	out := EffectiveUpstreamAccount{UpstreamAccount: r.view()}
	if len(r.Credential) == 0 {
		return out, nil
	}
	if u.cipher == nil {
		return EffectiveUpstreamAccount{}, errors.New("缺少应用密钥，无法解密上游凭证")
	}
	aad := accountAAD(r.ID, r.KeyVersion)
	if r.LegacyProtocolAAD {
		aad = legacyUpstreamAAD(r.Protocol, r.KeyVersion)
	}
	pt, err := u.cipher.Decrypt(aad, r.Credential)
	if err != nil {
		return EffectiveUpstreamAccount{}, fmt.Errorf("解密上游凭证失败：%w", err)
	}
	out.Credential = string(pt)
	return out, nil
}

func isPGCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func mapUpstreamWriteErr(err error) error {
	if isPGCode(err, "23505") {
		return ErrUpstreamAccountNameExists
	}
	return err
}

func (u *UpstreamStore) rowTx(db *gorm.DB, id int64, forUpdate bool) (upstreamAccountRow, error) {
	sql := `SELECT ` + upstreamAccountColumns + ` FROM upstream_accounts WHERE id = ?`
	if forUpdate {
		sql += ` FOR UPDATE`
	}
	var row upstreamAccountRow
	q := db.Raw(sql, id).Scan(&row)
	if q.Error != nil {
		return upstreamAccountRow{}, fmt.Errorf("读取上游账号失败：%w", q.Error)
	}
	if q.RowsAffected == 0 {
		return upstreamAccountRow{}, ErrUpstreamAccountNotFound
	}
	return row, nil
}

// List 返回全部上游账号元数据视图（按协议、优先级降序、ID 升序排列）。
func (u *UpstreamStore) List(ctx context.Context) ([]UpstreamAccount, error) {
	rows := []upstreamAccountRow{}
	if err := u.s.DB.WithContext(ctx).Raw(
		`SELECT ` + upstreamAccountColumns + ` FROM upstream_accounts ORDER BY protocol ASC, priority DESC, id ASC`,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取上游账号列表失败：%w", err)
	}
	out := make([]UpstreamAccount, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.view())
	}
	return out, nil
}

// Get 按 ID 返回上游账号元数据视图（不含凭证）。
func (u *UpstreamStore) Get(ctx context.Context, id int64) (UpstreamAccount, error) {
	row, err := u.rowTx(u.s.DB.WithContext(ctx), id, false)
	if err != nil {
		return UpstreamAccount{}, err
	}
	return row.view(), nil
}

// EffectiveAccount 返回指定账号解密后的生效信息（供连接测试与运行期解析使用）。
func (u *UpstreamStore) EffectiveAccount(ctx context.Context, id int64) (EffectiveUpstreamAccount, error) {
	row, err := u.rowTx(u.s.DB.WithContext(ctx), id, false)
	if err != nil {
		return EffectiveUpstreamAccount{}, err
	}
	return u.decryptRow(row)
}

// EffectiveAccounts 返回全库账号解密后的完整列表（供动态运行期池装配与热更新使用）。
func (u *UpstreamStore) EffectiveAccounts(ctx context.Context) ([]EffectiveUpstreamAccount, error) {
	rows := []upstreamAccountRow{}
	if err := u.s.DB.WithContext(ctx).Raw(
		`SELECT ` + upstreamAccountColumns + ` FROM upstream_accounts ORDER BY protocol ASC, priority DESC, id ASC`,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取上游生效账号失败：%w", err)
	}
	out := make([]EffectiveUpstreamAccount, 0, len(rows))
	for _, r := range rows {
		eff, err := u.decryptRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, eff)
	}
	return out, nil
}

// Create 新建上游账号并在同一事务内绑定以账号 ID 为 AAD 的加密凭证及发送热更新通知。
func (u *UpstreamStore) Create(ctx context.Context, in UpstreamAccountInput) (UpstreamAccount, error) {
	if err := u.requireCipherFor(in.Credential); err != nil {
		return UpstreamAccount{}, err
	}
	weight := normalizeWeight(in.Weight)

	var out UpstreamAccount
	err := u.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}

		var row upstreamAccountRow
		if err := tx.Raw(
			`INSERT INTO upstream_accounts (protocol, name, base_url, timeout_ms, model, priority, weight, enabled, key_version)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 RETURNING `+upstreamAccountColumns,
			string(in.Protocol), in.Name, in.BaseURL, in.TimeoutMS, in.Model, in.Priority, weight, in.Enabled, u.keyVersion,
		).Scan(&row).Error; err != nil {
			mapped := mapUpstreamWriteErr(err)
			if errors.Is(mapped, ErrUpstreamAccountNameExists) {
				return mapped
			}
			return fmt.Errorf("创建上游账号失败：%w", mapped)
		}

		if in.Credential != nil && *in.Credential != "" {
			ct, err := u.cipher.Encrypt(accountAAD(row.ID, u.keyVersion), []byte(*in.Credential))
			if err != nil {
				return fmt.Errorf("加密上游凭证失败：%w", err)
			}
			if err := tx.Raw(
				`UPDATE upstream_accounts SET credential_ciphertext = ?, legacy_protocol_aad = FALSE WHERE id = ? RETURNING `+upstreamAccountColumns,
				ct, row.ID,
			).Scan(&row).Error; err != nil {
				return fmt.Errorf("写入上游凭证密文失败：%w", err)
			}
		}

		if err := notifyChange(tx, upstreamChangeScope, version); err != nil {
			return fmt.Errorf("发出上游配置变更通知失败：%w", err)
		}
		out = row.view()
		return nil
	})
	if err != nil {
		return UpstreamAccount{}, err
	}
	return out, nil
}

// Update 按 ID 更新上游账号配置与可选凭证（三态：nil 保留、"" 清除、非空以新 AAD 替换）。
func (u *UpstreamStore) Update(ctx context.Context, id int64, in UpstreamAccountInput) (UpstreamAccount, error) {
	if err := u.requireCipherFor(in.Credential); err != nil {
		return UpstreamAccount{}, err
	}
	weight := normalizeWeight(in.Weight)

	var out UpstreamAccount
	err := u.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}

		existing, err := u.rowTx(tx, id, true)
		if err != nil {
			return err
		}
		if in.Protocol != "" && string(in.Protocol) != existing.Protocol {
			return ErrUpstreamProtocolMismatch
		}

		ciphertext := existing.Credential
		keyVersion := existing.KeyVersion
		legacyAAD := existing.LegacyProtocolAAD

		if in.Credential != nil {
			if *in.Credential == "" {
				ciphertext = nil
				keyVersion = u.keyVersion
				legacyAAD = false
			} else {
				ct, err := u.cipher.Encrypt(accountAAD(id, u.keyVersion), []byte(*in.Credential))
				if err != nil {
					return fmt.Errorf("加密上游凭证失败：%w", err)
				}
				ciphertext = ct
				keyVersion = u.keyVersion
				legacyAAD = false
			}
		}

		var updated upstreamAccountRow
		if err := tx.Raw(
			`UPDATE upstream_accounts
			 SET name = ?, base_url = ?, timeout_ms = ?, model = ?, priority = ?, weight = ?, enabled = ?,
			     credential_ciphertext = ?, key_version = ?, legacy_protocol_aad = ?, updated_at = now()
			 WHERE id = ?
			 RETURNING `+upstreamAccountColumns,
			in.Name, in.BaseURL, in.TimeoutMS, in.Model, in.Priority, weight, in.Enabled,
			ciphertext, keyVersion, legacyAAD, id,
		).Scan(&updated).Error; err != nil {
			mapped := mapUpstreamWriteErr(err)
			if errors.Is(mapped, ErrUpstreamAccountNameExists) {
				return mapped
			}
			return fmt.Errorf("更新上游账号失败：%w", mapped)
		}

		if err := notifyChange(tx, upstreamChangeScope, version); err != nil {
			return fmt.Errorf("发出上游配置变更通知失败：%w", err)
		}
		out = updated.view()
		return nil
	})
	if err != nil {
		return UpstreamAccount{}, err
	}
	return out, nil
}

// SetEnabled 启停指定上游账号并触发热更新。
func (u *UpstreamStore) SetEnabled(ctx context.Context, id int64, enabled bool) (UpstreamAccount, error) {
	var out UpstreamAccount
	err := u.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}
		var updated upstreamAccountRow
		q := tx.Raw(
			`UPDATE upstream_accounts SET enabled = ?, updated_at = now() WHERE id = ? RETURNING `+upstreamAccountColumns,
			enabled, id,
		).Scan(&updated)
		if q.Error != nil {
			return fmt.Errorf("切换上游账号状态失败：%w", q.Error)
		}
		if q.RowsAffected == 0 {
			return ErrUpstreamAccountNotFound
		}
		if err := notifyChange(tx, upstreamChangeScope, version); err != nil {
			return fmt.Errorf("发出上游配置变更通知失败：%w", err)
		}
		out = updated.view()
		return nil
	})
	if err != nil {
		return UpstreamAccount{}, err
	}
	return out, nil
}

// Delete 删除指定上游账号并触发热更新。
func (u *UpstreamStore) Delete(ctx context.Context, id int64) error {
	return u.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}
		res := tx.Exec(`DELETE FROM upstream_accounts WHERE id = ?`, id)
		if res.Error != nil {
			return fmt.Errorf("删除上游账号失败：%w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrUpstreamAccountNotFound
		}
		if err := notifyChange(tx, upstreamChangeScope, version); err != nil {
			return fmt.Errorf("发出上游配置变更通知失败：%w", err)
		}
		return nil
	})
}
