package auth

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// rowID 是 oidc_config 单行的标识，参与 AAD。
const rowID = "singleton"

// State 是 OIDC 配置的状态机阶段。
type State string

const (
	// StateUninitialized 尚未提交任何配置。
	StateUninitialized State = "uninitialized"
	// StateConfiguredUnverified 已提交并通过 discovery 校验，尚未完成验证登录。
	StateConfiguredUnverified State = "configured_unverified"
	// StateActive 已通过回调校验，初始化入口关闭，登录流程开放。
	StateActive State = "active"
)

// configRow 是 oidc_config 单行的完整内容。
type configRow struct {
	State            string `gorm:"column:state"`
	Issuer           string `gorm:"column:issuer"`
	ClientID         string `gorm:"column:client_id"`
	SecretCiphertext []byte `gorm:"column:secret_ciphertext"`
	KeyVersion       int    `gorm:"column:key_version"`
	RedirectURI      string `gorm:"column:redirect_uri"`
	TenantConstraint string `gorm:"column:tenant_constraint"`
	ConfigEpoch      int64  `gorm:"column:config_epoch"`
	InitTokenHash    []byte `gorm:"column:init_token_hash"`
	InitRevision     int64  `gorm:"column:init_revision"`
}

const selectRow = `SELECT state, issuer, client_id, secret_ciphertext, key_version, redirect_uri,
	tenant_constraint, config_epoch, init_token_hash, init_revision FROM oidc_config WHERE singleton`

// loadRow 读取单行。lock 为 true 时加 FOR UPDATE 行锁（须在事务内）。
func loadRow(ctx context.Context, db *gorm.DB, lock bool) (configRow, error) {
	var row configRow
	query := selectRow
	if lock {
		query += " FOR UPDATE"
	}
	res := db.WithContext(ctx).Raw(query).Scan(&row)
	if res.Error != nil {
		return configRow{}, fmt.Errorf("读取 OIDC 配置失败：%w", res.Error)
	}
	if res.RowsAffected == 0 {
		return configRow{}, errors.New("oidc_config 缺少预置行，请先执行数据库迁移")
	}
	return row, nil
}
