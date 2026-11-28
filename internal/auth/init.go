package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/store"
)

// 面向调用方（HTTP 层）的错误。错误文本不含 secret、令牌或密钥。
var (
	// ErrNotFound 表示初始化入口已关闭（状态为 active）。
	ErrNotFound = errors.New("资源不存在")
	// ErrInvalidToken 表示初始化令牌缺失或错误。
	ErrInvalidToken = errors.New("初始化令牌无效")
	// ErrRateLimited 表示错误令牌尝试过多，处于限速窗口内。
	ErrRateLimited = errors.New("错误令牌尝试过多，请稍后再试")
	// ErrConflict 表示并发请求先完成了写入，当前请求落败。
	ErrConflict = errors.New("配置已被并发修改，请重新读取状态后重试")
)

// Options 是 InitService 的依赖与可调参数。
type Options struct {
	Store  *store.Store
	Crypto *Crypto
	Logger *zap.Logger
	// AllowInsecureLoopback 放宽 HTTPS 要求：仅允许回环地址使用 HTTP（本机开发开关）。
	AllowInsecureLoopback bool
	// Transport 是对外 HTTP 请求使用的底层传输，为空时使用默认传输。测试用它信任自签证书。
	Transport http.RoundTripper
	// HTTPTimeout 是对外请求的总超时，默认 10 秒。
	HTTPTimeout time.Duration
	// MaxResponseBytes 是对外响应体上限，默认 1 MiB。
	MaxResponseBytes int64
	// MaxTokenFailures 与 TokenFailureWindow 控制错误令牌限速，默认每分钟 5 次。
	MaxTokenFailures   int
	TokenFailureWindow time.Duration
	// FlowTTL 是授权码流程记录的有效期，默认 10 分钟。
	FlowTTL time.Duration
	// SessionIdleTTL 是会话空闲过期时间，默认 30 分钟；SessionAbsoluteTTL 是绝对过期时间，默认 8 小时。
	SessionIdleTTL     time.Duration
	SessionAbsoluteTTL time.Duration
	// ReauthMaxAge 是"近期重新认证"的窗口，默认 5 分钟；同时作为授权请求的 max_age。
	ReauthMaxAge time.Duration
	// Now 是时钟，默认 time.Now。
	Now func() time.Time
}

// InitService 实现一次性初始化（令牌、配置加密存储、discovery 校验、授权码流程回调校验），
// 并在 OIDC 激活后承担登录、会话与管理员授权（TASK-20，见 session*.go）。
type InitService struct {
	st      *store.Store
	crypto  *Crypto
	logger  *zap.Logger
	opts    Options
	limiter *AttemptLimiter
	flows   *flowStore
}

// NewInitService 创建服务。
func NewInitService(opts Options) (*InitService, error) {
	if opts.Store == nil {
		return nil, errors.New("缺少 Store")
	}
	if opts.Crypto == nil {
		return nil, errors.New("缺少 Crypto")
	}
	if opts.Logger == nil {
		opts.Logger = zap.NewNop()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.MaxTokenFailures <= 0 {
		opts.MaxTokenFailures = 5
	}
	if opts.TokenFailureWindow <= 0 {
		opts.TokenFailureWindow = time.Minute
	}
	if opts.FlowTTL <= 0 {
		opts.FlowTTL = defaultFlowTTL
	}
	if opts.SessionIdleTTL <= 0 {
		opts.SessionIdleTTL = defaultSessionIdleTTL
	}
	if opts.SessionAbsoluteTTL <= 0 {
		opts.SessionAbsoluteTTL = defaultSessionAbsoluteTTL
	}
	if opts.ReauthMaxAge <= 0 {
		opts.ReauthMaxAge = defaultReauthMaxAge
	}
	return &InitService{
		flows:   newFlowStore(opts.FlowTTL, opts.Now),
		st:      opts.Store,
		crypto:  opts.Crypto,
		logger:  opts.Logger,
		opts:    opts,
		limiter: NewAttemptLimiter(opts.MaxTokenFailures, opts.TokenFailureWindow, opts.Now),
	}, nil
}

// Status 返回当前阶段。
func (s *InitService) Status(ctx context.Context) (State, error) {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return "", err
	}
	return State(row.State), nil
}

// Bootstrap 在启动时调用：
//   - 库中已有密文时必须能解密，否则返回 ErrDecrypt，服务应启动失败；
//   - 状态不是 active 时签发新的初始化令牌（覆盖旧哈希），明文只在日志中打印这一次。
func (s *InitService) Bootstrap(ctx context.Context) error {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return err
	}
	if len(row.SecretCiphertext) > 0 {
		if _, err := s.crypto.Decrypt(rowID, row.KeyVersion, row.SecretCiphertext); err != nil {
			return err
		}
	}
	if State(row.State) == StateActive {
		return nil
	}

	token, hash, err := GenerateInitToken()
	if err != nil {
		return err
	}
	res := s.st.DB.WithContext(ctx).Exec(
		`UPDATE oidc_config SET init_token_hash = ?, init_token_issued_at = now(), updated_at = now()
		 WHERE singleton AND state <> 'active'`, hash)
	if res.Error != nil {
		return fmt.Errorf("保存初始化令牌失败：%w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil // 期间已被激活
	}
	// 令牌明文只在这里打印一次，库中只有哈希。
	s.logger.Warn("OIDC 尚未完成初始化：请使用下列一次性初始化令牌完成初始化（仅显示一次，遗失请重启服务重新签发）",
		zap.String("state", row.State),
		zap.String("init_token", token))
	return nil
}

// InitRequest 是初始化提交的内容。ClientSecret 只写不读：任何响应、日志与错误都不回显。
type InitRequest struct {
	// Token 是一次性初始化令牌明文。
	Token string
	// Issuer 是 OIDC 提供方的 issuer（必须 HTTPS，开发开关下可放宽到回环 HTTP）。
	Issuer string
	// ClientID 与 ClientSecret 是在提供方注册的客户端凭据。
	ClientID     string
	ClientSecret string
	// RedirectURI 是在提供方登记的回调地址。
	RedirectURI string
	// TenantConstraint 是租户/域约束，格式见 ADR-0003 附录 B.4，空表示不限制。
	TenantConstraint string
}

// Submit 校验并保存 OIDC 配置，状态进入 configured_unverified。
// 仅在 uninitialized 与 configured_unverified 允许；active 后返回 ErrNotFound。
func (s *InitService) Submit(ctx context.Context, req InitRequest) error {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return err
	}
	if State(row.State) == StateActive {
		return ErrNotFound
	}
	if err := s.authorizeToken(req.Token, row); err != nil {
		return err
	}
	if err := s.validateRequest(req); err != nil {
		return err
	}
	if _, err := s.discover(ctx, req.Issuer); err != nil {
		s.logger.Warn("OIDC discovery 校验失败", zap.String("issuer", req.Issuer), zap.String("reason", err.Error()))
		return err
	}

	sealed, err := s.crypto.Encrypt(rowID, CurrentKeyVersion, []byte(req.ClientSecret))
	if err != nil {
		return fmt.Errorf("加密 client secret 失败：%w", err)
	}

	err = s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cur, err := loadRow(ctx, tx, true)
		if err != nil {
			return err
		}
		if State(cur.State) == StateActive {
			return ErrNotFound
		}
		if cur.InitRevision != row.InitRevision {
			return ErrConflict
		}
		res := tx.Exec(`UPDATE oidc_config SET state = 'configured_unverified', issuer = ?, client_id = ?,
			secret_ciphertext = ?, key_version = ?, redirect_uri = ?, tenant_constraint = ?,
			init_revision = init_revision + 1, updated_at = now() WHERE singleton`,
			req.Issuer, req.ClientID, sealed, CurrentKeyVersion, req.RedirectURI, req.TenantConstraint)
		return res.Error
	})
	if err != nil {
		return err
	}
	s.logger.Info("OIDC 配置已保存，等待验证登录", zap.String("issuer", req.Issuer), zap.String("client_id", req.ClientID))
	return nil
}

// authorizeToken 校验初始化令牌：限速窗口内一律拒绝（含正确令牌，防止暴力枚举）；
// 错误令牌计入失败，日志不记录令牌内容。
func (s *InitService) authorizeToken(token string, row configRow) error {
	if !s.limiter.Allow() {
		s.logger.Warn("初始化令牌错误次数过多，请求被限速")
		return ErrRateLimited
	}
	if !MatchInitToken(token, row.InitTokenHash) {
		s.limiter.Fail()
		s.logger.Warn("初始化令牌校验失败")
		return ErrInvalidToken
	}
	s.limiter.Reset()
	return nil
}

// validateRequest 校验提交内容的格式（不访问网络）。
func (s *InitService) validateRequest(req InitRequest) error {
	if err := s.checkURL("issuer", req.Issuer); err != nil {
		return err
	}
	if strings.TrimSpace(req.ClientID) == "" {
		return invalid("client id 不能为空")
	}
	if req.ClientSecret == "" {
		return invalid("client secret 不能为空")
	}
	if err := s.checkURL("redirect URI", req.RedirectURI); err != nil {
		return err
	}
	if _, err := ParseTenantConstraint(req.TenantConstraint); err != nil {
		return invalid("%s", err.Error())
	}
	return nil
}
