package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"go.uber.org/zap"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

const (
	defaultFlowTTL = 10 * time.Minute
	maxFlows       = 1024
)

// 授权码流程的错误。
var (
	// ErrNotConfigured 表示尚未提交 OIDC 配置（状态为 uninitialized）。
	ErrNotConfigured = errors.New("OIDC 尚未提交配置，请先完成配置提交")
	// ErrNotActive 表示 OIDC 尚未激活，登录流程不开放（G3）。
	ErrNotActive = errors.New("OIDC 尚未完成初始化，登录流程未开放")
	// ErrBusy 表示进行中的授权流程过多。
	ErrBusy = errors.New("进行中的授权流程过多，请稍后再试")
	// ErrCallbackInvalid 是所有回调校验失败的统一目标，具体原因见 CallbackError.Reason。
	ErrCallbackInvalid = errors.New("回调校验失败")
)

// FlowPurpose 是授权码流程的用途。
type FlowPurpose string

const (
	// PurposeVerification 是初始化阶段的验证登录：成功后配置从 configured_unverified 变为 active。
	PurposeVerification FlowPurpose = "verification"
	// PurposeLogin 是 active 之后的普通登录：回调通过后落库用户并创建会话。
	PurposeLogin FlowPurpose = "login"
	// PurposeReauth 是已登录管理员的重新认证：授权请求带 max_age，回调要求 auth_time 在窗口内。
	PurposeReauth FlowPurpose = "reauth"
)

// CallbackReason 标识回调校验失败的具体原因。
type CallbackReason string

const (
	ReasonState     CallbackReason = "state"     // state 未知、过期、已使用，或配置在流程期间已变更
	ReasonBinding   CallbackReason = "binding"   // state 与发起流程的浏览器 Cookie 不一致（ADR-0003 附录 B.5）
	ReasonExchange  CallbackReason = "exchange"  // 授权码换取令牌失败
	ReasonSignature CallbackReason = "signature" // ID Token 缺失、格式错误或签名无效
	ReasonIssuer    CallbackReason = "iss"       // iss 与配置不一致
	ReasonAudience  CallbackReason = "aud"       // aud 不含本客户端，或 azp 不匹配
	ReasonNonce     CallbackReason = "nonce"     // nonce 缺失或不一致
	ReasonExpired   CallbackReason = "expired"   // ID Token 已过期
	ReasonClaims    CallbackReason = "claims"    // 必要声明缺失（如 sub）
	ReasonTenant    CallbackReason = "tenant"    // 租户/域约束不满足
	ReasonAuthTime  CallbackReason = "auth_time" // 重新认证时 auth_time 缺失、过旧或在未来
)

// CallbackError 是回调校验失败。消息不含授权码、令牌或 secret。
type CallbackError struct {
	Reason CallbackReason
	Msg    string
}

func (e *CallbackError) Error() string {
	return "回调校验失败（" + string(e.Reason) + "）：" + e.Msg
}

// Is 使 errors.Is(err, ErrCallbackInvalid) 对所有 CallbackError 成立。
func (e *CallbackError) Is(target error) bool { return target == ErrCallbackInvalid }

func cbErr(reason CallbackReason, msg string) error { return &CallbackError{Reason: reason, Msg: msg} }

// VerifiedIdentity 是通过全部回调校验的身份，由会话层落库用户并创建会话。
type VerifiedIdentity struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	// AuthTime 是提供方报告的认证时间；未提供时为零值。
	AuthTime time.Time
}

// AuthResult 是 CompleteAuthorization 的结果。
type AuthResult struct {
	Purpose  FlowPurpose
	Identity VerifiedIdentity
	// revision 是回调校验通过后配置应有的 init_revision；落库用户与会话的事务据此确认配置未再变更。
	revision int64
}

type flow struct {
	purpose  FlowPurpose
	nonce    string
	verifier string
	revision int64
	// binding 是浏览器绑定值的 SHA-256：回调必须携带发起流程时下发给同一浏览器的原值。
	binding []byte
	created time.Time
}

// Authorization 是一次已登记的授权码流程：跳转地址，以及必须下发给发起浏览器的绑定值。
// Binding 是机密：只能通过该浏览器的 HttpOnly Cookie 回送，不得进入 URL、日志或响应体。
type Authorization struct {
	URL     string
	Binding string
}

// flowStore 在进程内存中保存进行中的授权码流程：一次性消费、有过期时间、数量有上限。
type flowStore struct {
	mu  sync.Mutex
	m   map[string]flow
	ttl time.Duration
	now func() time.Time
}

func newFlowStore(ttl time.Duration, now func() time.Time) *flowStore {
	return &flowStore{m: map[string]flow{}, ttl: ttl, now: now}
}

func (f *flowStore) put(state string, fl flow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.m) >= maxFlows {
		for k, v := range f.m {
			if f.expired(v) {
				delete(f.m, k)
			}
		}
		if len(f.m) >= maxFlows {
			return ErrBusy
		}
	}
	fl.created = f.now()
	f.m[state] = fl
	return nil
}

func (f *flowStore) expired(fl flow) bool { return !f.now().Before(fl.created.Add(f.ttl)) }

// take 取出并删除流程记录；不存在或已过期时返回 false。
func (f *flowStore) take(state string) (flow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.m[state]
	delete(f.m, state)
	if !ok || f.expired(fl) {
		return flow{}, false
	}
	return fl, true
}

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机数失败：%w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// oauthConfig 用库中配置构造 oauth2.Config，并重新做 discovery 校验。
func (s *InitService) oauthConfig(ctx context.Context, row configRow) (*oauth2.Config, *oidc.Provider, error) {
	secret, err := s.crypto.Decrypt(rowID, row.KeyVersion, row.SecretCiphertext)
	if err != nil {
		return nil, nil, err
	}
	provider, err := s.discover(ctx, row.Issuer)
	if err != nil {
		return nil, nil, err
	}
	return &oauth2.Config{
		ClientID:     row.ClientID,
		ClientSecret: string(secret),
		Endpoint:     provider.Endpoint(),
		RedirectURL:  row.RedirectURI,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}, provider, nil
}

// begin 生成 state、nonce 与 PKCE 并登记流程，返回授权地址。
func (s *InitService) begin(ctx context.Context, row configRow, purpose FlowPurpose, opts ...oauth2.AuthCodeOption) (Authorization, error) {
	cfg, _, err := s.oauthConfig(ctx, row)
	if err != nil {
		return Authorization{}, err
	}
	state, err := randomString()
	if err != nil {
		return Authorization{}, err
	}
	nonce, err := randomString()
	if err != nil {
		return Authorization{}, err
	}
	binding, err := randomString()
	if err != nil {
		return Authorization{}, err
	}
	verifier := oauth2.GenerateVerifier()
	if err := s.flows.put(state, flow{
		purpose: purpose, nonce: nonce, verifier: verifier, revision: row.InitRevision,
		binding: hashToken(binding),
	}); err != nil {
		return Authorization{}, err
	}
	return Authorization{
		URL:     cfg.AuthCodeURL(state, append([]oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)}, opts...)...),
		Binding: binding,
	}, nil
}

// StartVerification 在 configured_unverified 阶段开始验证登录，需要初始化令牌。
func (s *InitService) StartVerification(ctx context.Context, token string) (Authorization, error) {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return Authorization{}, err
	}
	switch State(row.State) {
	case StateActive:
		return Authorization{}, ErrNotFound
	case StateUninitialized:
		return Authorization{}, ErrNotConfigured
	}
	if err := s.authorizeToken(token, row); err != nil {
		return Authorization{}, err
	}
	return s.begin(ctx, row, PurposeVerification)
}

// StartLogin 在 active 阶段开始普通登录流程（/auth/login 使用）。
func (s *InitService) StartLogin(ctx context.Context) (Authorization, error) {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return Authorization{}, err
	}
	if State(row.State) != StateActive {
		return Authorization{}, ErrNotActive
	}
	return s.begin(ctx, row, PurposeLogin)
}

// StartReauth 开始重新认证流程：授权请求携带 max_age，要求提供方在认证已超过窗口时重新认证。
// 回调仍会自行校验 auth_time，不信任提供方一定遵守了 max_age。
func (s *InitService) StartReauth(ctx context.Context) (Authorization, error) {
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return Authorization{}, err
	}
	if State(row.State) != StateActive {
		return Authorization{}, ErrNotActive
	}
	maxAge := strconv.Itoa(int(s.opts.ReauthMaxAge.Seconds()))
	return s.begin(ctx, row, PurposeReauth, oauth2.SetAuthURLParam("max_age", maxAge))
}

// CompleteAuthorization 处理 IdP 回调：校验 state，用 PKCE 换取令牌，校验 ID Token 的
// 签名、iss、aud、nonce、过期时间与租户/域约束，输出已验证身份。
// binding 必须是发起流程时下发给同一浏览器的绑定值（Cookie 回送），否则在换取授权码之前即拒绝。
// 用途为验证登录时，校验通过后原子地把配置置为 active 并作废初始化令牌。
func (s *InitService) CompleteAuthorization(ctx context.Context, state, code, binding string) (*AuthResult, error) {
	fl, ok := s.flows.take(state)
	if !ok {
		return nil, s.fail(cbErr(ReasonState, "state 未知、已过期或已被使用"))
	}
	if binding == "" || subtle.ConstantTimeCompare(hashToken(binding), fl.binding) != 1 {
		return nil, s.fail(cbErr(ReasonBinding, "state 与发起登录的浏览器不一致"))
	}
	row, err := loadRow(ctx, s.st.DB, false)
	if err != nil {
		return nil, err
	}
	want := StateActive
	if fl.purpose == PurposeVerification {
		want = StateConfiguredUnverified
	}
	if State(row.State) != want || row.InitRevision != fl.revision {
		return nil, s.fail(cbErr(ReasonState, "配置已在授权过程中变更，请重新开始"))
	}

	cfg, provider, err := s.oauthConfig(ctx, row)
	if err != nil {
		return nil, err
	}
	httpCtx := s.clientContext(ctx)
	tok, err := cfg.Exchange(httpCtx, code, oauth2.VerifierOption(fl.verifier))
	if err != nil {
		return nil, s.fail(cbErr(ReasonExchange, "令牌端点拒绝了授权码换取请求"))
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return nil, s.fail(cbErr(ReasonSignature, "令牌响应缺少 id_token"))
	}

	identity, err := s.verifyIDToken(httpCtx, provider, row, fl, raw)
	if err != nil {
		return nil, s.fail(err)
	}

	revision := fl.revision
	if fl.purpose == PurposeVerification {
		if err := s.activate(ctx, fl.revision); err != nil {
			return nil, err
		}
		revision++ // activate 递增了 init_revision
		s.logger.Info("OIDC 验证登录通过，已激活", zap.String("issuer", row.Issuer))
	}
	return &AuthResult{Purpose: fl.purpose, Identity: *identity, revision: revision}, nil
}

func (s *InitService) fail(err error) error {
	var cerr *CallbackError
	if errors.As(err, &cerr) {
		s.logger.Warn("OIDC 回调校验失败", zap.String("reason", string(cerr.Reason)))
	}
	return err
}

// verifyIDToken 用 go-oidc 校验签名，其余声明逐项自行校验，以便给出明确原因。
func (s *InitService) verifyIDToken(ctx context.Context, provider *oidc.Provider, row configRow, fl flow, raw string) (*VerifiedIdentity, error) {
	verifier := provider.Verifier(&oidc.Config{
		ClientID:          row.ClientID,
		SkipClientIDCheck: true,
		SkipIssuerCheck:   true,
		SkipExpiryCheck:   true,
	})
	idt, err := verifier.Verify(ctx, raw)
	if err != nil {
		return nil, cbErr(ReasonSignature, "ID Token 签名无效或格式错误")
	}
	if idt.Issuer != row.Issuer {
		return nil, cbErr(ReasonIssuer, "ID Token 的 iss 与配置不一致")
	}
	if !slices.Contains(idt.Audience, row.ClientID) {
		return nil, cbErr(ReasonAudience, "ID Token 的 aud 不包含本客户端")
	}

	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		return nil, cbErr(ReasonClaims, "ID Token 声明无法解析")
	}
	if len(idt.Audience) > 1 {
		if azp, _ := claims["azp"].(string); azp != row.ClientID {
			return nil, cbErr(ReasonAudience, "ID Token 含多个 aud 时 azp 必须是本客户端")
		}
	}
	if !idt.Expiry.After(s.opts.Now()) {
		return nil, cbErr(ReasonExpired, "ID Token 已过期")
	}
	if idt.Nonce == "" || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(fl.nonce)) != 1 {
		return nil, cbErr(ReasonNonce, "ID Token 的 nonce 缺失或不一致")
	}
	if idt.Subject == "" {
		return nil, cbErr(ReasonClaims, "ID Token 缺少 sub")
	}
	constraint, err := ParseTenantConstraint(row.TenantConstraint)
	if err != nil {
		return nil, cbErr(ReasonTenant, "库中的租户/域约束格式无效")
	}
	if err := constraint.Check(claims); err != nil {
		return nil, cbErr(ReasonTenant, "身份不满足租户/域约束")
	}
	if fl.purpose == PurposeReauth {
		at, ok := claims["auth_time"].(float64)
		if !ok {
			return nil, cbErr(ReasonAuthTime, "ID Token 缺少 auth_time，无法确认近期重新认证")
		}
		if !authTimeFresh(time.Unix(int64(at), 0), s.opts.Now(), s.opts.ReauthMaxAge) {
			return nil, cbErr(ReasonAuthTime, "提供方报告的认证时间已超过重新认证窗口")
		}
	}

	id := &VerifiedIdentity{Issuer: row.Issuer, Subject: idt.Subject}
	id.Email, _ = claims["email"].(string)
	id.Name, _ = claims["name"].(string)
	id.EmailVerified, _ = claims["email_verified"].(bool)
	if at, ok := claims["auth_time"].(float64); ok {
		id.AuthTime = time.Unix(int64(at), 0)
	}
	return id, nil
}

// activate 把配置从 configured_unverified 原子地置为 active 并清除令牌哈希。
// 以 init_revision 做比较交换：配置在流程期间被重新提交则失败。
func (s *InitService) activate(ctx context.Context, revision int64) error {
	return s.st.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cur, err := loadRow(ctx, tx, true)
		if err != nil {
			return err
		}
		if State(cur.State) != StateConfiguredUnverified || cur.InitRevision != revision {
			return cbErr(ReasonState, "配置已在授权过程中变更，请重新开始")
		}
		return tx.Exec(`UPDATE oidc_config SET state = 'active', init_token_hash = NULL,
			init_revision = init_revision + 1, updated_at = now() WHERE singleton`).Error
	})
}
