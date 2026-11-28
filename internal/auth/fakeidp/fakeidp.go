// Package fakeidp 提供测试用的假 OIDC 提供方：discovery、JWKS、授权端点与令牌端点。
//
// 仅依赖标准库。通过 Behavior 可以制造各类违规（issuer 不一致、缺少端点、签名错误、
// aud/nonce/exp 异常、响应过大等），用于验证 internal/auth 的校验逻辑。
package fakeidp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Behavior 描述假 IdP 的可调行为。零值即"一切正常"。
type Behavior struct {
	// DiscoveryIssuer 非空时覆盖 discovery 文档中的 issuer 字段。
	DiscoveryIssuer string
	// OmitDiscovery 列出要从 discovery 文档中删除的字段名（如 "jwks_uri"）。
	OmitDiscovery []string
	// DiscoveryStatus 非 0 时 discovery 端点返回该状态码。
	DiscoveryStatus int
	// DiscoveryPadding 为 discovery 响应追加的填充字节数，用于测试响应体上限。
	DiscoveryPadding int
	// DiscoveryDelay 让 discovery 响应延迟，用于测试超时。
	DiscoveryDelay time.Duration
	// WrongSignature 使 ID Token 用另一把密钥签名（kid 不变），验签必须失败。
	WrongSignature bool
	// Mutate 在签发 ID Token 前修改声明，用来制造 iss/aud/nonce/exp 等违规。
	Mutate func(claims map[string]any)
	// Subject、Email 是 ID Token 的 sub 与 email（email 为空则不放入）。
	Subject string
	Email   string
	// Claims 是追加到 ID Token 的声明（如 tid、hd）。
	Claims map[string]any
	// AuthTime 是 ID Token 中 auth_time 声明对应的"用户上次认证时间"；零值表示每次授权都视为刚刚认证。
	// 设为过去的时间可模拟提供方复用了旧的单点登录会话（即使请求带了 max_age 也不重新认证）。
	AuthTime time.Time
	// OmitAuthTime 使 ID Token 不含 auth_time，用于模拟不支持该声明的提供方。
	OmitAuthTime bool
}

// AuthRequest 是授权端点收到的请求参数。
type AuthRequest struct {
	ClientID            string
	RedirectURI         string
	State               string
	Nonce               string
	CodeChallenge       string
	CodeChallengeMethod string
	Scope               string
	// LoginHint 非空时，令牌端点以其作为 sub（email 为 "<hint>@example.com"），便于同一假 IdP 并发扮演多个用户。
	LoginHint string
	// MaxAge、Prompt 原样记录授权请求中的同名参数，供测试断言。
	MaxAge string
	Prompt string
}

// Server 是假 IdP。
type Server struct {
	*httptest.Server
	// ClientID、ClientSecret 是令牌端点接受的客户端凭据。
	ClientID     string
	ClientSecret string
	// Now 是签发 ID Token（iat、exp、默认 auth_time）使用的时钟，默认 time.Now；
	// 测试推进被测服务的假时钟时，应让两者保持一致。
	Now func() time.Time

	mu       sync.Mutex
	behavior Behavior
	codes    map[string]AuthRequest
	requests []AuthRequest
	tokenN   int
}

// New 启动 HTTP 假 IdP（仅限测试，issuer 为 http://127.0.0.1:端口）。
func New(t testing.TB) *Server {
	t.Helper()
	return start(t, false)
}

// NewTLS 启动 HTTPS 假 IdP（自签证书，使用 Client() 访问）。
func NewTLS(t testing.TB) *Server {
	t.Helper()
	return start(t, true)
}

func start(t testing.TB, tls bool) *Server {
	s := &Server{
		ClientID:     "delens-client",
		ClientSecret: "SENTINEL-CLIENT-SECRET-7f3a",
		behavior:     Behavior{Subject: "user-1", Email: "user1@example.com"},
		codes:        map[string]AuthRequest{},
		Now:          time.Now,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("/jwks", s.jwks)
	mux.HandleFunc("/authorize", s.authorize)
	mux.HandleFunc("/token", s.token)
	if tls {
		s.Server = httptest.NewTLSServer(mux)
	} else {
		s.Server = httptest.NewServer(mux)
	}
	t.Cleanup(s.Server.Close)
	return s
}

// Issuer 返回 issuer（即服务根地址）。
func (s *Server) Issuer() string { return s.Server.URL }

// Set 在锁内修改行为。
func (s *Server) Set(f func(b *Behavior)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.behavior)
}

func (s *Server) snapshot() Behavior {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.behavior
}

// AuthRequests 返回授权端点收到的全部请求（拷贝）。
func (s *Server) AuthRequests() []AuthRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AuthRequest(nil), s.requests...)
}

// TokenRequests 返回令牌端点被调用的次数。
func (s *Server) TokenRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokenN
}

// Login 模拟浏览器访问授权地址并返回回调参数（code、state）。不跟随重定向。
func (s *Server) Login(t testing.TB, authURL string) url.Values {
	t.Helper()
	client := s.Server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Get(authURL)
	if err != nil {
		t.Fatalf("访问授权地址失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("授权端点应返回 302，实际 %d", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("解析 Location 失败：%v", err)
	}
	return loc.Query()
}

func (s *Server) discovery(w http.ResponseWriter, r *http.Request) {
	b := s.snapshot()
	if b.DiscoveryDelay > 0 {
		select {
		case <-time.After(b.DiscoveryDelay):
		case <-r.Context().Done():
			return
		}
	}
	if b.DiscoveryStatus != 0 {
		http.Error(w, "discovery 失败", b.DiscoveryStatus)
		return
	}
	issuer := s.Issuer()
	if b.DiscoveryIssuer != "" {
		issuer = b.DiscoveryIssuer
	}
	doc := map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                s.Issuer() + "/authorize",
		"token_endpoint":                        s.Issuer() + "/token",
		"jwks_uri":                              s.Issuer() + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
	}
	for _, k := range b.OmitDiscovery {
		delete(doc, k)
	}
	if b.DiscoveryPadding > 0 {
		doc["padding"] = strings.Repeat("x", b.DiscoveryPadding)
	}
	writeJSON(w, doc)
}

func (s *Server) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := &goodKey().PublicKey
	writeJSON(w, map[string]any{"keys": []map[string]any{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": keyID,
		"n": b64(pub.N.Bytes()),
		"e": b64(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := AuthRequest{
		ClientID:            q.Get("client_id"),
		RedirectURI:         q.Get("redirect_uri"),
		State:               q.Get("state"),
		Nonce:               q.Get("nonce"),
		CodeChallenge:       q.Get("code_challenge"),
		CodeChallengeMethod: q.Get("code_challenge_method"),
		Scope:               q.Get("scope"),
		LoginHint:           q.Get("login_hint"),
		MaxAge:              q.Get("max_age"),
		Prompt:              q.Get("prompt"),
	}
	if req.ClientID != s.ClientID || req.RedirectURI == "" || q.Get("response_type") != "code" {
		http.Error(w, "无效的授权请求", http.StatusBadRequest)
		return
	}
	code := randString()
	s.mu.Lock()
	s.codes[code] = req
	s.requests = append(s.requests, req)
	s.mu.Unlock()

	loc, err := url.Parse(req.RedirectURI)
	if err != nil {
		http.Error(w, "无效的 redirect_uri", http.StatusBadRequest)
		return
	}
	lq := loc.Query()
	lq.Set("code", code)
	lq.Set("state", req.State)
	loc.RawQuery = lq.Encode()
	http.Redirect(w, r, loc.String(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.tokenN++
	s.mu.Unlock()

	if err := r.ParseForm(); err != nil {
		tokenError(w, "invalid_request")
		return
	}
	id, secret, hasBasic := r.BasicAuth()
	if hasBasic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != s.ClientID || secret != s.ClientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	if r.PostForm.Get("grant_type") != "authorization_code" {
		tokenError(w, "unsupported_grant_type")
		return
	}

	s.mu.Lock()
	req, ok := s.codes[r.PostForm.Get("code")]
	delete(s.codes, r.PostForm.Get("code")) // 授权码一次性
	s.mu.Unlock()
	if !ok || r.PostForm.Get("redirect_uri") != req.RedirectURI {
		tokenError(w, "invalid_grant")
		return
	}
	if req.CodeChallenge != "" {
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if req.CodeChallengeMethod != "S256" || b64(sum[:]) != req.CodeChallenge {
			tokenError(w, "invalid_grant")
			return
		}
	}

	b := s.snapshot()
	now := s.Now()
	claims := map[string]any{
		"iss": s.Issuer(),
		"aud": s.ClientID,
		"sub": b.Subject,
		"iat": now.Unix(),
		"exp": now.Add(time.Hour).Unix(),
	}
	if req.Nonce != "" {
		claims["nonce"] = req.Nonce
	}
	if b.Email != "" {
		claims["email"] = b.Email
	}
	if !b.OmitAuthTime {
		at := b.AuthTime
		if at.IsZero() {
			at = now
		}
		claims["auth_time"] = at.Unix()
	}
	if req.LoginHint != "" {
		claims["sub"] = req.LoginHint
		claims["email"] = req.LoginHint + "@example.com"
	}
	for k, v := range b.Claims {
		claims[k] = v
	}
	if b.Mutate != nil {
		b.Mutate(claims)
	}
	key := goodKey()
	if b.WrongSignature {
		key = otherKey()
	}
	idToken, err := signJWT(key, claims)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"access_token": "fake-access-token",
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
	})
}

func tokenError(w http.ResponseWriter, code string) {
	w.WriteHeader(http.StatusBadRequest)
	writeJSON(w, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

const keyID = "fake-key-1"

var (
	keysOnce sync.Once
	keyGood  *rsa.PrivateKey
	keyOther *rsa.PrivateKey
)

func initKeys() {
	keysOnce.Do(func() {
		var err error
		if keyGood, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if keyOther, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
}

func goodKey() *rsa.PrivateKey  { initKeys(); return keyGood }
func otherKey() *rsa.PrivateKey { initKeys(); return keyOther }

func signJWT(key *rsa.PrivateKey, claims map[string]any) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": keyID})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signing := b64(header) + "." + b64(payload)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("签名失败：%w", err)
	}
	return signing + "." + b64(sig), nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func randString() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b64(b)
}
