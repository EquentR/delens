package auth

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// 本地认证的对外错误。错误文本不含密码或哈希。
var (
	// ErrInvalidCredentials 统一表示"用户名不存在"与"密码错误"，不区分原因，避免枚举用户名。
	ErrInvalidCredentials = errors.New("用户名或密码错误")
	// ErrPendingAuthorization 表示账号存在但尚待管理员授权，不签发会话。
	ErrPendingAuthorization = errors.New("账号尚待管理员授权，暂时无法登录")
)

// HasUsers 报告库中是否已有任何用户。初始化状态接口据此决定是否开放注册。
func (s *InitService) HasUsers(ctx context.Context) (bool, error) {
	var n int
	if err := s.st.DB.WithContext(ctx).Raw(`SELECT count(*) FROM users`).Row().Scan(&n); err != nil {
		return false, fmt.Errorf("统计用户失败：%w", err)
	}
	return n > 0, nil
}

// RegisterLocalAdmin 注册首个本地管理员（ADR-0003 附录 D.2）。
// 仅当 users 表为空时开放；并发注册经 oidc_config 行锁串行化，只有一个成功，其余返回 ErrNotFound。
func (s *InitService) RegisterLocalAdmin(ctx context.Context, username, password string) (User, error) {
	if err := ValidateUsername(username); err != nil {
		return User{}, err
	}
	if err := ValidatePassword(password); err != nil {
		return User{}, err
	}
	// 哈希在事务外计算：bcrypt 耗时较长，不占用行锁。
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, fmt.Errorf("加密密码失败：%w", err)
	}

	var user User
	now := s.opts.Now()
	err = s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 与配置变更、授权/撤销共用同一把行锁，把并发注册串行化。
		if _, err := lockConfig(ctx, tx); err != nil {
			return err
		}
		var n int
		if err := tx.Raw(`SELECT count(*) FROM users`).Row().Scan(&n); err != nil {
			return fmt.Errorf("统计用户失败：%w", err)
		}
		if n > 0 {
			return ErrNotFound // 已有用户：注册入口永久关闭
		}
		return tx.Raw(`INSERT INTO users (issuer, subject, username, password_hash, email, display_name, is_admin, status, created_at, last_login_at)
			VALUES ('local', ?, ?, ?, '', ?, true, 'active', ?, NULL) RETURNING `+userColumns,
			username, username, hash, username, now).Scan(&user).Error
	})
	if err != nil {
		return user, err
	}
	s.logger.Info("首个本地管理员已注册，初始化入口关闭")
	return user, nil
}

// LoginLocal 校验本地用户名与密码，通过则签发会话（auth_source='local'）。
// 失败统一返回 ErrInvalidCredentials；pending 与 revoked 账号分别返回对应错误，均不签发会话。
func (s *InitService) LoginLocal(ctx context.Context, username, password string) (string, User, error) {
	var user User
	q := s.st.DB.WithContext(ctx).Raw(`SELECT `+userColumns+` FROM users WHERE username = ?`, username).Scan(&user)
	if q.Error != nil {
		return "", User{}, fmt.Errorf("读取用户失败：%w", q.Error)
	}
	var hash string
	if q.RowsAffected > 0 && user.PasswordHash != nil {
		hash = *user.PasswordHash
	}
	// 无论用户是否存在（或是否为纯 OIDC 用户）都执行一次 bcrypt 对比，
	// 避免时间侧信道枚举用户名。
	if hash == "" {
		hash = dummyBcryptHash
	}
	if q.RowsAffected == 0 || CheckPassword(hash, password) != nil {
		return "", User{}, ErrInvalidCredentials
	}
	switch user.Status {
	case UserRevoked:
		return "", User{}, ErrAccountRevoked
	case UserPending:
		return "", User{}, ErrPendingAuthorization
	}

	token, err := randomString()
	if err != nil {
		return "", User{}, err
	}
	now := s.opts.Now()
	var epoch int64
	if err := s.st.DB.WithContext(ctx).Raw(`SELECT config_epoch FROM oidc_config WHERE singleton`).Row().Scan(&epoch); err != nil {
		return "", User{}, fmt.Errorf("读取配置纪元失败：%w", err)
	}
	err = s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`,
			now, now.Add(-s.opts.SessionIdleTTL)).Error; err != nil {
			return fmt.Errorf("清理过期会话失败：%w", err)
		}
		if err := tx.Exec(`INSERT INTO sessions (token_hash, user_id, config_epoch, created_at, last_seen_at, expires_at, auth_source)
			VALUES (?, ?, ?, ?, ?, ?, 'local')`,
			blob(hashToken(token)), user.ID, epoch, now, now, now.Add(s.opts.SessionAbsoluteTTL)).Error; err != nil {
			return fmt.Errorf("创建会话失败：%w", err)
		}
		return tx.Exec(`UPDATE users SET last_login_at = ? WHERE id = ?`, now, user.ID).Error
	})
	if err != nil {
		return "", User{}, err
	}
	user.LastLoginAt = &now
	return token, user, nil
}

// dummyBcryptHash 是合法 bcrypt 格式的占位哈希，用于用户不存在时仍执行一次对比（时间侧信道防护）。
// 值是 "dummy" 的 bcrypt 结果，任何真实密码都不会与之匹配。
const dummyBcryptHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// ResetPassword 由管理员重置用户密码：bcrypt 更新，并在同一事务内删除该用户全部会话（ADR-0003 附录 D.7）。
func (s *InitService) ResetPassword(ctx context.Context, id int64, password string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return fmt.Errorf("加密密码失败：%w", err)
	}
	return s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
		if res.Error != nil {
			return fmt.Errorf("重置密码失败：%w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrUserNotFound
		}
		if err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id).Error; err != nil {
			return fmt.Errorf("删除会话失败：%w", err)
		}
		return nil
	})
}
