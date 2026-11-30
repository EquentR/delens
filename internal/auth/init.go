package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/store"
)

// 面向调用方（HTTP 层）的错误。错误文本不含 secret、令牌或密钥。
var (
	// ErrNotFound 表示入口已关闭（例如已有用户后访问注册接口）。
	ErrNotFound = errors.New("资源不存在")
)

// Options 是 InitService 的依赖与可调参数。
type Options struct {
	Store  *store.Store
	Crypto *Crypto
	Logger *zap.Logger
	// AllowInsecureLoopback 放宽 HTTPS 要求：仅允许回环地址使用 HTTP（本机开发开关）。
	AllowInsecureLoopback bool
	// AllowInsecureCookie 放宽 Cookie 的 Secure 属性（仅限开发/内网 HTTP 调试，默认 false）。
	AllowInsecureCookie bool
	// Transport 是对外 HTTP 请求使用的底层传输，为空时使用默认传输。测试用它信任自签证书。
	Transport http.RoundTripper
	// HTTPTimeout 是对外请求的总超时，默认 10 秒。
	HTTPTimeout time.Duration
	// MaxResponseBytes 是对外响应体上限，默认 1 MiB。
	MaxResponseBytes int64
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

// InitService 承担本地管理员注册、本地登录、可选 OIDC 的配置校验与授权码流程回调校验，
// 以及会话与管理员授权（ADR-0003 附录 D，见 session*.go 与 local*.go）。
type InitService struct {
	st     *store.Store
	crypto *Crypto
	logger *zap.Logger
	opts   Options
	flows  *flowStore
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
		flows:  newFlowStore(opts.FlowTTL, opts.Now),
		st:     opts.Store,
		crypto: opts.Crypto,
		logger: opts.Logger,
		opts:   opts,
	}, nil
}

// Status 返回 OIDC 配置的当前状态（unconfigured / active）。
func (s *InitService) Status(ctx context.Context) (State, error) {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return "", err
	}
	return State(row.State), nil
}

// Bootstrap 在启动时调用：库中已有 OIDC 密文时必须能解密，否则返回 ErrDecrypt，服务应启动失败
// （提示需同时恢复数据库与应用密钥）。初始化令牌机制已随本地认证架构废弃（ADR-0003 附录 D.2），
// 启动时不再签发任何令牌。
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
	return nil
}

// validateConfig 校验 OIDC 配置提交内容的格式（不访问网络）。
func (s *InitService) validateConfig(req UpdateRequest) error {
	if err := s.checkURL("issuer", req.Issuer); err != nil {
		return err
	}
	if strings.TrimSpace(req.ClientID) == "" {
		return invalid("client id 不能为空")
	}
	if err := s.checkURL("redirect URI", req.RedirectURI); err != nil {
		return err
	}
	if _, err := ParseTenantConstraint(req.TenantConstraint); err != nil {
		return invalid("%s", err.Error())
	}
	return nil
}
