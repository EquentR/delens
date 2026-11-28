package auth

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// 会话与用户相关的错误。错误文本不含令牌、secret 或身份细节。
var (
	// ErrUnauthenticated 表示没有有效会话：缺失、伪造、已过期、已被撤销或因配置变更而失效。
	ErrUnauthenticated = errors.New("未登录或会话已失效，请重新登录")
	// ErrAccountRevoked 表示账号已被管理员撤销，不创建会话。
	ErrAccountRevoked = errors.New("账号已被管理员撤销，无法登录")
	// ErrUserNotFound 表示目标用户不存在。
	ErrUserNotFound = errors.New("用户不存在")
	// ErrLastAdmin 表示不得撤销最后一名管理员。
	ErrLastAdmin = errors.New("不能撤销最后一名管理员")
	// ErrReauthRequired 表示该操作需要近期重新认证。
	ErrReauthRequired = errors.New("此操作需要近期重新认证，请先重新验证身份")
	// ErrReauthMismatch 表示重新认证的身份与当前会话用户不是同一人。
	ErrReauthMismatch = errors.New("重新认证的身份与当前登录用户不一致")
)

// 用户状态。
const (
	UserPending = "pending"
	UserActive  = "active"
	UserRevoked = "revoked"
)

const (
	defaultSessionIdleTTL     = 30 * time.Minute
	defaultSessionAbsoluteTTL = 8 * time.Hour
	defaultReauthMaxAge       = 5 * time.Minute
	// sessionTouchInterval 限制 last_seen_at 的写入频率，避免每个请求都写库。
	sessionTouchInterval = time.Minute
	// authTimeSkew 是 IdP 与本服务时钟允许的偏差。
	authTimeSkew = time.Minute
)

// User 是用户的对外视图：不含任何密钥或令牌。
type User struct {
	ID          int64      `gorm:"column:id" json:"id"`
	Issuer      string     `gorm:"column:issuer" json:"-"`
	Subject     string     `gorm:"column:subject" json:"subject"`
	Username    *string    `gorm:"column:username" json:"username"`
	Email       string     `gorm:"column:email" json:"email"`
	DisplayName string     `gorm:"column:display_name" json:"display_name"`
	IsAdmin     bool       `gorm:"column:is_admin" json:"is_admin"`
	Status      string     `gorm:"column:status" json:"status"`
	CreatedAt   time.Time  `gorm:"column:created_at" json:"created_at"`
	LastLoginAt *time.Time `gorm:"column:last_login_at" json:"last_login_at"`
	// PasswordHash 是 bcrypt 哈希（纯 OIDC 用户为 NULL），只在认证内部使用：
	// JSON 不输出（json:"-"），不得进入日志。
	PasswordHash *string `gorm:"column:password_hash" json:"-"`
}

const userColumns = `id, issuer, subject, username, email, display_name, is_admin, status, created_at, last_login_at, password_hash`

// Session 是一次已校验的会话。不含令牌，也不含令牌哈希。
type Session struct {
	ID          int64
	User        User
	AuthTime    *time.Time
	ExpiresAt   time.Time
	ConfigEpoch int64
}

type sessionRow struct {
	SessionID    int64      `gorm:"column:session_id"`
	AuthTime     *time.Time `gorm:"column:auth_time"`
	AuthSource   string     `gorm:"column:auth_source"`
	LastSeenAt   time.Time  `gorm:"column:last_seen_at"`
	ExpiresAt    time.Time  `gorm:"column:expires_at"`
	SessionEpoch int64      `gorm:"column:session_epoch"`
	CurrentEpoch int64      `gorm:"column:current_epoch"`
	UID          int64      `gorm:"column:u_id"`
	UIssuer      string     `gorm:"column:u_issuer"`
	USubject     string     `gorm:"column:u_subject"`
	UUsername    *string    `gorm:"column:u_username"`
	UEmail       string     `gorm:"column:u_email"`
	UName        string     `gorm:"column:u_name"`
	UIsAdmin     bool       `gorm:"column:u_is_admin"`
	UStatus      string     `gorm:"column:u_status"`
	UCreatedAt   time.Time  `gorm:"column:u_created_at"`
	ULastLogin   *time.Time `gorm:"column:u_last_login"`
}

// blob 把 []byte 作为单个 bytea 参数传给 GORM：裸 []byte 在多参数的 Exec/Raw 中会被展开成表达式列表。
type blob []byte

func (b blob) Value() (driver.Value, error) { return []byte(b), nil }

// lockConfig 对 oidc_config 单行加行锁，序列化所有"改变用户/会话集合"的事务：
// 首次登录选举管理员、授权/撤销、配置变更。
func lockConfig(ctx context.Context, tx *gorm.DB) (configRow, error) {
	return loadRow(ctx, tx, true)
}

// activeAdminCount 统计全局活跃管理员数量。管理员与 issuer 无关（ADR-0003 附录 D）：
// 本地管理员始终存在时 OIDC 用户永不被自动提升。
func activeAdminCount(tx *gorm.DB) (int, error) {
	var n int
	err := tx.Raw(`SELECT count(*) FROM users WHERE is_admin AND status = 'active'`).Row().Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("统计管理员失败：%w", err)
	}
	return n, nil
}

// establishSession 处理 OIDC 回调通过后的用户落库与会话创建（ADR-0003 附录 D.4）：
//   - 用户存在且 active：签发会话（auth_source='oidc'）；
//   - 用户存在且 pending/revoked：不签发会话，返回对应错误；
//   - 用户不存在：自动创建 pending 用户（username 从 email/preferred_username 派生），不签发会话。
//
// 与旧架构不同：OIDC 用户一律不再自动成为管理员——首个管理员由本地注册产生。
// 换 issuer 后也没有自动提权（附录 D.7）。
// establishSession 处理 OIDC 回调通过后的用户落库与会话创建（ADR-0003 附录 D.4）：
//   - 用户存在且 active：签发会话（auth_source='oidc'）；
//   - 用户存在且 pending/revoked：不签发会话，返回对应错误；
//   - 用户不存在：自动创建 pending 用户（username 从 email/preferred_username 派生），不签发会话。
//
// 新建 pending 用户必须真正落库（否则管理员无可授权对象）：创建在提交的事务内完成，
// "不签发会话"以返回 ErrPendingAuthorization 表达，但该错误不得使创建用户的事务回滚。
//
// 与旧架构不同：OIDC 用户一律不再自动成为管理员——首个管理员由本地注册产生。
// 换 issuer 后也没有自动提权（附录 D.7）。
func (s *InitService) establishSession(ctx context.Context, res *AuthResult) (string, User, error) {
	token, err := randomString()
	if err != nil {
		return "", User{}, err
	}
	now := s.opts.Now()
	id := res.Identity
	var user User
	// pendingErr 记录"用户存在或已创建但不可签发会话"的原因，在事务提交后返回；
	// 与事务回滚性错误区分：它不阻断提交。
	var pendingErr error
	err = s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cfg, err := lockConfig(ctx, tx)
		if err != nil {
			return err
		}
		if State(cfg.State) != StateActive || cfg.InitRevision != res.revision {
			return cbErr(ReasonState, "配置已在授权过程中变更，请重新开始")
		}

		q := tx.Raw(`SELECT `+userColumns+` FROM users WHERE issuer = ? AND subject = ? FOR UPDATE`, id.Issuer, id.Subject).Scan(&user)
		if q.Error != nil {
			return fmt.Errorf("读取用户失败：%w", q.Error)
		}
		if q.RowsAffected == 0 {
			username, err := s.allocateUsername(tx, DeriveUsername(id.Email, id.PreferredUsername, id.Subject))
			if err != nil {
				return err
			}
			err = tx.Raw(`INSERT INTO users (issuer, subject, username, email, display_name, is_admin, status, created_at, last_login_at)
				VALUES (?, ?, ?, ?, ?, false, 'pending', ?, NULL) RETURNING `+userColumns,
				id.Issuer, id.Subject, username, id.Email, id.Name, now).Scan(&user).Error
			if err != nil {
				return fmt.Errorf("创建用户失败：%w", err)
			}
			// 新建的 pending 用户随事务提交落库；不创建会话。
			pendingErr = ErrPendingAuthorization
			return nil
		}
		switch user.Status {
		case UserRevoked:
			pendingErr = ErrAccountRevoked
			return nil
		case UserPending:
			pendingErr = ErrPendingAuthorization
			return nil
		}
		err = tx.Exec(`UPDATE users SET email = ?, display_name = ?, last_login_at = ? WHERE id = ?`,
			id.Email, id.Name, now, user.ID).Error
		if err != nil {
			return fmt.Errorf("更新用户失败：%w", err)
		}

		// 顺带清理已过期的会话。
		if err := tx.Exec(`DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`,
			now, now.Add(-s.opts.SessionIdleTTL)).Error; err != nil {
			return fmt.Errorf("清理过期会话失败：%w", err)
		}
		var authTime *time.Time
		if !id.AuthTime.IsZero() {
			at := id.AuthTime
			if at.After(now) {
				at = now
			}
			authTime = &at
		}
		err = tx.Exec(`INSERT INTO sessions (token_hash, user_id, config_epoch, created_at, last_seen_at, expires_at, auth_time, auth_source)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'oidc')`,
			blob(hashToken(token)), user.ID, cfg.ConfigEpoch, now, now, now.Add(s.opts.SessionAbsoluteTTL), authTime).Error
		if err != nil {
			return fmt.Errorf("创建会话失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return "", user, err
	}
	// 事务已提交（pending/revoked 用户已落库）；此时才返回"不签发会话"的原因。
	if pendingErr != nil {
		return "", user, pendingErr
	}
	return token, user, nil
}

// allocateUsername 为派生用户名解决唯一性冲突：冲突时在截断后的基础名上追加短后缀。
// 调用方须持有 oidc_config 行锁，因此并发的 OIDC 首登被串行化，不会读到相同的空闲名。
func (s *InitService) allocateUsername(tx *gorm.DB, base string) (*string, error) {
	if len(base) > usernameMaxLen-6 {
		base = base[:usernameMaxLen-6]
	}
	candidate := base
	for i := 0; i < 100; i++ {
		var n int
		if err := tx.Raw(`SELECT count(*) FROM users WHERE username = ?`, candidate).Row().Scan(&n); err != nil {
			return nil, fmt.Errorf("检查用户名冲突失败：%w", err)
		}
		if n == 0 {
			return &candidate, nil
		}
		suffix, err := randomString()
		if err != nil {
			return nil, err
		}
		// 取 base64url 前缀中的合法字符（[A-Za-z0-9_-] 本就属于合法集合）做短后缀。
		candidate = base + "-" + suffix[:4]
	}
	return nil, fmt.Errorf("无法为 OIDC 用户分配用户名")
}

// LoadSession 按令牌取出会话并校验：存在、未过绝对期限、未过空闲期限、配置纪元一致、用户未被撤销。
// 校验通过时滑动更新最近访问时间；失效的会话被删除。任何失败都返回 ErrUnauthenticated。
func (s *InitService) LoadSession(ctx context.Context, token string) (*Session, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	var r sessionRow
	q := s.st.DB.WithContext(ctx).Raw(`
		SELECT s.id AS session_id, s.auth_time, s.auth_source, s.last_seen_at, s.expires_at, s.config_epoch AS session_epoch,
		       c.config_epoch AS current_epoch,
		       u.id AS u_id, u.issuer AS u_issuer, u.subject AS u_subject, u.username AS u_username, u.email AS u_email,
		       u.display_name AS u_name, u.is_admin AS u_is_admin, u.status AS u_status,
		       u.created_at AS u_created_at, u.last_login_at AS u_last_login
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		CROSS JOIN oidc_config c
		WHERE s.token_hash = ?`, blob(hashToken(token))).Scan(&r)
	if q.Error != nil {
		return nil, fmt.Errorf("读取会话失败：%w", q.Error)
	}
	if q.RowsAffected == 0 {
		return nil, ErrUnauthenticated
	}
	now := s.opts.Now()
	// OIDC 会话跟随 config_epoch（配置变更后失效）；本地会话（auth_source='local'）豁免——
	// UpdateOIDC 只删除 OIDC 会话行，本地管理员在 OIDC 切换过程中不会被踢出（ADR-0003 附录 D.5）。
	epochMismatch := r.AuthSource != "local" && r.SessionEpoch != r.CurrentEpoch
	if !now.Before(r.ExpiresAt) || !now.Before(r.LastSeenAt.Add(s.opts.SessionIdleTTL)) ||
		epochMismatch || r.UStatus == UserRevoked {
		_ = s.st.DB.WithContext(ctx).Exec(`DELETE FROM sessions WHERE id = ?`, r.SessionID).Error
		return nil, ErrUnauthenticated
	}
	if now.Sub(r.LastSeenAt) >= sessionTouchInterval {
		if err := s.st.DB.WithContext(ctx).Exec(`UPDATE sessions SET last_seen_at = ? WHERE id = ?`, now, r.SessionID).Error; err != nil {
			return nil, fmt.Errorf("更新会话访问时间失败：%w", err)
		}
	}
	return &Session{
		ID:          r.SessionID,
		AuthTime:    r.AuthTime,
		ExpiresAt:   r.ExpiresAt,
		ConfigEpoch: r.SessionEpoch,
		User: User{
			ID: r.UID, Issuer: r.UIssuer, Subject: r.USubject, Username: r.UUsername, Email: r.UEmail, DisplayName: r.UName,
			IsAdmin: r.UIsAdmin, Status: r.UStatus, CreatedAt: r.UCreatedAt, LastLoginAt: r.ULastLogin,
		},
	}, nil
}

// DestroySession 销毁令牌对应的会话。令牌不存在时不报错（登出幂等）。
func (s *InitService) DestroySession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if err := s.st.DB.WithContext(ctx).Exec(`DELETE FROM sessions WHERE token_hash = ?`, blob(hashToken(token))).Error; err != nil {
		return fmt.Errorf("销毁会话失败：%w", err)
	}
	return nil
}

// RecentlyAuthenticated 报告会话是否在近期完成过认证（auth_time 在 ReauthMaxAge 内）。
// 提供方未报告 auth_time 的会话视为未近期认证，需要走重新认证流程。
func (s *InitService) RecentlyAuthenticated(sess *Session) bool {
	if sess == nil || sess.AuthTime == nil {
		return false
	}
	return authTimeFresh(*sess.AuthTime, s.opts.Now(), s.opts.ReauthMaxAge)
}

func authTimeFresh(authTime, now time.Time, maxAge time.Duration) bool {
	if authTime.After(now.Add(authTimeSkew)) {
		return false
	}
	return now.Sub(authTime) <= maxAge
}

// CompleteReauth 在重新认证回调通过后，把会话的 auth_time 更新为提供方报告的认证时间。
func (s *InitService) CompleteReauth(ctx context.Context, sess *Session, id VerifiedIdentity) error {
	if id.Issuer != sess.User.Issuer || id.Subject != sess.User.Subject {
		return ErrReauthMismatch
	}
	if id.AuthTime.IsZero() {
		return cbErr(ReasonAuthTime, "ID Token 缺少 auth_time")
	}
	res := s.st.DB.WithContext(ctx).Exec(`UPDATE sessions SET auth_time = ? WHERE id = ?`, id.AuthTime, sess.ID)
	if res.Error != nil {
		return fmt.Errorf("更新会话认证时间失败：%w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrUnauthenticated
	}
	return nil
}

// ListUsers 按创建顺序返回全部用户。
func (s *InitService) ListUsers(ctx context.Context) ([]User, error) {
	users := []User{}
	if err := s.st.DB.WithContext(ctx).Raw(`SELECT ` + userColumns + ` FROM users ORDER BY id`).Scan(&users).Error; err != nil {
		return nil, fmt.Errorf("读取用户列表失败：%w", err)
	}
	return users, nil
}

// GrantUser 授权用户（pending 或 revoked → active）。已授权时幂等。
func (s *InitService) GrantUser(ctx context.Context, id int64) (User, error) {
	var u User
	err := s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockConfig(ctx, tx); err != nil {
			return err
		}
		q := tx.Raw(`UPDATE users SET status = 'active' WHERE id = ? RETURNING `+userColumns, id).Scan(&u)
		if q.Error != nil {
			return fmt.Errorf("授权用户失败：%w", q.Error)
		}
		if q.RowsAffected == 0 {
			return ErrUserNotFound
		}
		return nil
	})
	return u, err
}

// RevokeUser 撤销用户并在同一事务内删除其全部会话，因此撤销立即生效。
// 不允许撤销最后一名管理员。已撤销时幂等。
func (s *InitService) RevokeUser(ctx context.Context, id int64) (User, error) {
	var u User
	err := s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockConfig(ctx, tx); err != nil {
			return err
		}
		q := tx.Raw(`SELECT `+userColumns+` FROM users WHERE id = ? FOR UPDATE`, id).Scan(&u)
		if q.Error != nil {
			return fmt.Errorf("读取用户失败：%w", q.Error)
		}
		if q.RowsAffected == 0 {
			return ErrUserNotFound
		}
		if u.IsAdmin && u.Status == UserActive {
			n, err := activeAdminCount(tx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
		if err := tx.Raw(`UPDATE users SET status = 'revoked' WHERE id = ? RETURNING `+userColumns, id).Scan(&u).Error; err != nil {
			return fmt.Errorf("撤销用户失败：%w", err)
		}
		if err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id).Error; err != nil {
			return fmt.Errorf("删除会话失败：%w", err)
		}
		return nil
	})
	return u, err
}
