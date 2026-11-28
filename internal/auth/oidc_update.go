package auth

import (
	"context"
	"fmt"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// UpdateRequest 是 PUT /api/oidc 的内容。ClientSecret 只写不读：留空表示沿用现有 secret，
// 但仅当 issuer 与 client id 都没有变化时允许。
type UpdateRequest struct {
	Issuer           string
	ClientID         string
	ClientSecret     string
	RedirectURI      string
	TenantConstraint string
}

// UpdateOIDC 变更已激活的 OIDC 配置，返回新的 config_epoch。
//
//  1. 调用者会话必须近期重新认证（auth_time 在 ReauthMaxAge 内），否则 ErrReauthRequired；
//  2. 新配置先做格式与 discovery 校验，失败时数据库不发生任何变化（保留旧配置）；
//  3. 事务内锁行写入新配置，config_epoch 与 init_revision 递增，并删除全部会话。
func (s *InitService) UpdateOIDC(ctx context.Context, sess *Session, req UpdateRequest) (int64, error) {
	if !s.RecentlyAuthenticated(sess) {
		return 0, ErrReauthRequired
	}
	if err := s.validateUpdate(req); err != nil {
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
		if State(cur.State) != StateActive {
			return ErrNotActive
		}
		// 会话在读取之后、加锁之前可能已因其他配置变更而失效。
		if cur.ConfigEpoch != sess.ConfigEpoch {
			return ErrUnauthenticated
		}
		sealed := cur.SecretCiphertext
		keyVersion := cur.KeyVersion
		if req.ClientSecret != "" {
			sealed, err = s.crypto.Encrypt(rowID, CurrentKeyVersion, []byte(req.ClientSecret))
			if err != nil {
				return fmt.Errorf("加密 client secret 失败：%w", err)
			}
			keyVersion = CurrentKeyVersion
		} else if req.Issuer != cur.Issuer || req.ClientID != cur.ClientID {
			return invalid("更换 issuer 或 client id 时必须同时提供 client secret")
		}
		err = tx.Raw(`UPDATE oidc_config SET issuer = ?, client_id = ?, secret_ciphertext = ?, key_version = ?,
			redirect_uri = ?, tenant_constraint = ?, config_epoch = config_epoch + 1,
			init_revision = init_revision + 1, updated_at = ? WHERE singleton RETURNING config_epoch`,
			req.Issuer, req.ClientID, sealed, keyVersion, req.RedirectURI, req.TenantConstraint, s.opts.Now()).Row().Scan(&epoch)
		if err != nil {
			return fmt.Errorf("写入 OIDC 配置失败：%w", err)
		}
		if err := tx.Exec(`DELETE FROM sessions`).Error; err != nil {
			return fmt.Errorf("使会话失效失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return epoch, nil
}

// validateUpdate 校验变更内容的格式（不访问网络）。client secret 可留空。
func (s *InitService) validateUpdate(req UpdateRequest) error {
	probe := InitRequest{
		Issuer: req.Issuer, ClientID: req.ClientID, ClientSecret: "x",
		RedirectURI: req.RedirectURI, TenantConstraint: req.TenantConstraint,
	}
	return s.validateRequest(probe)
}
