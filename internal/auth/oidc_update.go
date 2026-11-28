package auth

import (
	"context"
	"fmt"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// UpdateRequest 是 PUT /api/oidc 的内容。ClientSecret 只写不读：首次配置必须提供；
// 变更时留空表示沿用现有 secret，但仅当 issuer 与 client id 都没有变化时允许。
type UpdateRequest struct {
	Issuer           string
	ClientID         string
	ClientSecret     string
	RedirectURI      string
	TenantConstraint string
}

// UpdateOIDC 配置或更新 OIDC（ADR-0003 附录 D.5/D.6）：
//   - 不再需要近期重新认证（与所有管理写接口一致，仅需有效管理员会话）；
//   - 新配置先做格式与 discovery 校验，失败时数据库不发生任何变化（保留旧配置）；
//   - 成功后状态置为 active，config_epoch 与 init_revision 递增（使进行中的 OIDC 流程作废），
//     并只删除 auth_source='oidc' 的会话；本地密码会话不受影响。
func (s *InitService) UpdateOIDC(ctx context.Context, req UpdateRequest) (int64, error) {
	if err := s.validateConfig(req); err != nil {
		return 0, err
	}
	if _, err := s.discover(ctx, req.Issuer); err != nil {
		s.logger.Warn("OIDC 配置变更的 discovery 校验失败，保留旧配置", zap.String("issuer", req.Issuer), zap.String("reason", err.Error()))
		return 0, err
	}

	var epoch int64
	err := s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cur, err := lockConfig(ctx, tx)
		if err != nil {
			return err
		}
		sealed := cur.SecretCiphertext
		keyVersion := cur.KeyVersion
		switch {
		case req.ClientSecret != "":
			sealed, err = s.crypto.Encrypt(rowID, CurrentKeyVersion, []byte(req.ClientSecret))
			if err != nil {
				return fmt.Errorf("加密 client secret 失败：%w", err)
			}
			keyVersion = CurrentKeyVersion
		case len(cur.SecretCiphertext) == 0:
			return invalid("首次配置必须提供 client secret")
		case req.Issuer != cur.Issuer || req.ClientID != cur.ClientID:
			return invalid("更换 issuer 或 client id 时必须同时提供 client secret")
		}
		err = tx.Raw(`UPDATE oidc_config SET state = 'active', issuer = ?, client_id = ?, secret_ciphertext = ?, key_version = ?,
			redirect_uri = ?, tenant_constraint = ?, config_epoch = config_epoch + 1,
			init_revision = init_revision + 1, updated_at = ? WHERE singleton RETURNING config_epoch`,
			req.Issuer, req.ClientID, sealed, keyVersion, req.RedirectURI, req.TenantConstraint, s.opts.Now()).Row().Scan(&epoch)
		if err != nil {
			return fmt.Errorf("写入 OIDC 配置失败：%w", err)
		}
		// 仅使 OIDC 会话失效；本地会话（auth_source='local'）继续可用。
		if err := tx.Exec(`DELETE FROM sessions WHERE auth_source = 'oidc'`).Error; err != nil {
			return fmt.Errorf("使会话失效失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return epoch, nil
}

// ClearOIDC 清除 OIDC 配置并回到 unconfigured：OIDC 登录入口关闭（409），OIDC 会话失效。
// 本地会话不受影响（ADR-0003 附录 D.6）。
func (s *InitService) ClearOIDC(ctx context.Context) error {
	return s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockConfig(ctx, tx); err != nil {
			return err
		}
		err := tx.Exec(`UPDATE oidc_config SET state = 'unconfigured', issuer = '', client_id = '',
			secret_ciphertext = NULL, redirect_uri = '', tenant_constraint = '',
			config_epoch = config_epoch + 1, init_revision = init_revision + 1, updated_at = ? WHERE singleton`,
			s.opts.Now()).Error
		if err != nil {
			return fmt.Errorf("清除 OIDC 配置失败：%w", err)
		}
		if err := tx.Exec(`DELETE FROM sessions WHERE auth_source = 'oidc'`).Error; err != nil {
			return fmt.Errorf("使会话失效失败：%w", err)
		}
		return nil
	})
}

// OIDCInfo 是 OIDC 配置的脱敏视图：不含 secret 或其密文。
type OIDCInfo struct {
	State            State  `json:"state"`
	Issuer           string `json:"issuer"`
	ClientID         string `json:"client_id"`
	RedirectURI      string `json:"redirect_uri"`
	TenantConstraint string `json:"tenant_constraint"`
	// HasSecret 报告是否已保存 secret（值本身只写不读）。
	HasSecret bool `json:"has_secret"`
}

// OIDCConfig 读取 OIDC 配置的脱敏元数据。
func (s *InitService) OIDCConfig(ctx context.Context) (OIDCInfo, error) {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return OIDCInfo{}, err
	}
	return OIDCInfo{
		State:            State(row.State),
		Issuer:           row.Issuer,
		ClientID:         row.ClientID,
		RedirectURI:      row.RedirectURI,
		TenantConstraint: row.TenantConstraint,
		HasSecret:        len(row.SecretCiphertext) > 0,
	}, nil
}
