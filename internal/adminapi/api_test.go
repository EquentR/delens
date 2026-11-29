package adminapi_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/upstream"
)

// --- 测试替身 ---

type fakeAuthz struct{}

func (fakeAuthz) RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}
func (fakeAuthz) RequireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}
func (fakeAuthz) RequireSession() gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}

type fakeKeys struct {
	created       []store.APIKey
	list          []store.APIKey
	err           error
	lastEncrypted []byte // 最近一次 Create 落库的密文，供加解密格式断言
}

func (f *fakeKeys) Create(_ context.Context, hash, encrypted []byte, name string, by int64) (store.APIKey, error) {
	f.lastEncrypted = encrypted
	k := store.APIKey{ID: int64(len(f.created) + 1), Name: name, Status: store.APIKeyActive}
	f.created = append(f.created, k)
	return k, f.err
}
func (f *fakeKeys) List(context.Context) ([]store.APIKey, error) { return f.list, f.err }
func (f *fakeKeys) Disable(_ context.Context, id int64) (store.APIKey, error) {
	if id == 999 {
		return store.APIKey{}, store.ErrAPIKeyNotFound
	}
	return store.APIKey{ID: id, Status: store.APIKeyDisabled}, f.err
}
func (f *fakeKeys) Enable(_ context.Context, id int64) (store.APIKey, error) {
	if id == 999 {
		return store.APIKey{}, store.ErrAPIKeyNotFound
	}
	return store.APIKey{ID: id, Status: store.APIKeyActive}, f.err
}
func (f *fakeKeys) Delete(_ context.Context, id int64) error {
	if id == 999 {
		return store.ErrAPIKeyNotFound
	}
	return f.err
}

type fakeUpstreamStore struct {
	saved []store.UpsertInput
	err   error
}

func (f *fakeUpstreamStore) Upsert(_ context.Context, _ domain.Protocol, in store.UpsertInput) error {
	f.saved = append(f.saved, in)
	return f.err
}

type fakeResolver struct {
	eff adminapi.EffectiveUpstream
	err error
}

func (f fakeResolver) Resolve(context.Context, domain.Protocol) (adminapi.EffectiveUpstream, error) {
	return f.eff, f.err
}

func upstreamEndpointForTest() upstream.Endpoint {
	return upstream.Endpoint{URL: "https://up.example.com/v1", APIKey: upstream.NewSecret("secret")}
}

// testAppKey 是测试用的 32 字节应用密钥（非真实凭证）。
var testAppKey = []byte("0123456789abcdef0123456789abcdef")

func newAPI(keys keyStoreT, ups upstreamStoreT, res adminapi.UpstreamResolver) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := adminapi.New(adminapi.Deps{Auth: fakeAuthz{}, Keys: keys, Upstream: ups, Resolver: res, AppKey: testAppKey})
	api.Mount(r)
	return r
}

type keyStoreT = interface {
	Create(context.Context, []byte, []byte, string, int64) (store.APIKey, error)
	List(context.Context) ([]store.APIKey, error)
	Disable(context.Context, int64) (store.APIKey, error)
	Enable(context.Context, int64) (store.APIKey, error)
	Delete(context.Context, int64) error
}
type upstreamStoreT = interface {
	Upsert(context.Context, domain.Protocol, store.UpsertInput) error
}

func do(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// --- API Key 接口 ---

func TestCreateKey单次返回明文(t *testing.T) {
	keys := &fakeKeys{}
	r := newAPI(keys, &fakeUpstreamStore{}, fakeResolver{})
	rec := do(r, http.MethodPost, "/api/api-keys", `{"name":"生产调用方"}`)

	require.Equal(t, http.StatusCreated, rec.Code)
	var body struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		Key  string `json:"key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "生产调用方", body.Name)
	assert.True(t, callerkey.Validate(body.Key), "返回的密钥应合法")
	assert.True(t, strings.HasPrefix(body.Key, callerkey.Prefix))
}

func TestCreateKey名称过长拒绝(t *testing.T) {
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{}, fakeResolver{})
	rec := do(r, http.MethodPost, "/api/api-keys", `{"name":"`+strings.Repeat("x", 200)+`"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestListKeys不含密钥材料(t *testing.T) {
	keys := &fakeKeys{list: []store.APIKey{{ID: 1, Name: "a", Status: "active"}}}
	r := newAPI(keys, &fakeUpstreamStore{}, fakeResolver{})
	rec := do(r, http.MethodGet, "/api/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "key_hash")
	// 设计（阶段 4 明确）：列表返回服务端解密后的明文 key 字段；
	// 但密文本身（key_encrypted）不得出现在响应中——它只对服务端有意义。
	assert.NotContains(t, rec.Body.String(), "key_encrypted")
}

// TestKey加解密往返使用secrets格式 验证阶段 2 加密归一：创建时密文是
// secrets.Cipher 的二进制格式（nonce‖密文，非 hex 字符串），列表接口能解密还原明文。
func TestKey加解密往返使用secrets格式(t *testing.T) {
	keys := &fakeKeys{}
	r := newAPI(keys, &fakeUpstreamStore{}, fakeResolver{})

	// 创建一个密钥。
	rec := do(r, http.MethodPost, "/api/api-keys", `{"name":"往返测试"}`)
	require.Equal(t, http.StatusCreated, rec.Code)
	var created struct {
		ID  int64  `json:"id"`
		Key string `json:"key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.NotEmpty(t, created.Key)

	// 落库的密文：必须是二进制 nonce‖ciphertext（secrets 格式），
 	// 而不是 hex 编码字符串（旧手工格式）。hex 字符串只含 [0-9a-f]，
	// 二进制密文几乎必然含有非 hex 字符。
	require.NotEmpty(t, keys.lastEncrypted, "fake 应记录落库密文")
	if isHexString(string(keys.lastEncrypted)) {
		t.Fatalf("密文仍是旧 hex 字符串格式，未归一到 secrets.Cipher 二进制格式")
	}

	// 用同一密文喂给列表接口，应解密出与创建时相同的明文。
	keys.list = []store.APIKey{{ID: created.ID, Name: "往返测试", Status: "active", KeyEncrypted: keys.lastEncrypted}}
	rec = do(r, http.MethodGet, "/api/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), created.Key, "列表接口应解密还原签发时的明文")
}

// TestKey解密兼容旧hex格式 验证向后兼容：加密归一（阶段 2）之前签发的密钥
// 以 hex 编码的 GCM 密文（nonce‖ct，无 AAD）落库。新代码必须仍能解密它们，
// 否则已部署实例的历史密钥在列表中全部失明（code-review 发现 S-1）。
func TestKey解密兼容旧hex格式(t *testing.T) {
	// 用旧格式手工构造密文：hex(nonce‖GCM(plaintext))，无 AAD——复刻被删除的
	// adminapi.encryptKey / store.DecryptKey 的格式。
	plaintext := "dlns-legacykey000000000000000000000000000000000000"
	legacyHex := buildLegacyHexCipher(t, testAppKey, plaintext)

	keys := &fakeKeys{list: []store.APIKey{{ID: 9, Name: "旧密钥", Status: "active", KeyEncrypted: []byte(legacyHex)}}}
	r := newAPI(keys, &fakeUpstreamStore{}, fakeResolver{})
	rec := do(r, http.MethodGet, "/api/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), plaintext, "旧 hex 格式密文必须仍能解密")
}

func isHexString(s string) bool {
	if len(s) == 0 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// buildLegacyHexCipher 复刻加密归一前的旧密钥格式：hex(nonce‖AES-256-GCM(plaintext))，
// 无 AAD。仅用于测试向后兼容的解密回退。
func buildLegacyHexCipher(t *testing.T, key []byte, plaintext string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	nonce := make([]byte, gcm.NonceSize())
	// 测试用确定性 nonce（不依赖随机性即可复现格式）。
	for i := range nonce {
		nonce[i] = byte(i)
	}
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return hex.EncodeToString(ct)
}

func TestDisableKey不存在返回404(t *testing.T) {
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{}, fakeResolver{})
	rec := do(r, http.MethodPost, "/api/api-keys/999/disable", `{}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDisableKey成功(t *testing.T) {
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{}, fakeResolver{})
	rec := do(r, http.MethodPost, "/api/api-keys/3/disable", `{}`)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "disabled")
}

// --- 上游配置接口 ---

func TestPutUpstream写入成功(t *testing.T) {
	ups := &fakeUpstreamStore{}
	r := newAPI(&fakeKeys{}, ups, fakeResolver{})
	cred := "secret-token"
	body := `{"base_url":"https://up.example.com/v1","timeout_ms":5000,"credential":"` + cred + `"}`
	rec := do(r, http.MethodPut, "/api/upstreams/systemone", body)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, ups.saved, 1)
	assert.Equal(t, "https://up.example.com/v1", ups.saved[0].BaseURL)
	assert.Equal(t, 5000, ups.saved[0].TimeoutMS)
	require.NotNil(t, ups.saved[0].Credential)
	assert.Equal(t, cred, *ups.saved[0].Credential)
}

func TestPutUpstream非法输入拒绝(t *testing.T) {
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{}, fakeResolver{})
	for name, body := range map[string]string{
		"空地址":    `{"base_url":"","timeout_ms":1000}`,
		"非http":  `{"base_url":"ftp://x","timeout_ms":1000}`,
		"超时过大":   `{"base_url":"https://x","timeout_ms":999999}`,
		"未知协议路径": ``,
	} {
		if body == "" {
			continue
		}
		rec := do(r, http.MethodPut, "/api/upstreams/systemone", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
	}
	rec := do(r, http.MethodPut, "/api/upstreams/unknown", `{"base_url":"https://x","timeout_ms":1}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "未知协议")
}

func TestListUpstreams脱敏且不包含凭证(t *testing.T) {
	res := fakeResolver{eff: adminapi.EffectiveUpstream{
		Endpoint: upstreamEndpointForTest(),
		Source:   "db",
	}}
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{}, res)
	rec := do(r, http.MethodGet, "/api/upstreams", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "secret")
	assert.Contains(t, rec.Body.String(), "has_credential")
}

// TestTestUpstream错误诊断含具体信息 验证连接测试的错误返回对管理员有诊断价值：
// 包含实际请求的 URL 与上游响应体摘要（脱敏），而非只有"HTTP 400 错误"。
func TestTestUpstream错误诊断含具体信息(t *testing.T) {
	// 起一个总是返回 400 +json 错误体的假上游。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found: delens-probe"}}`))
	}))
	defer srv.Close()

	// 已保存配置指向假上游（URL 为完整地址语义）。
	res := fakeResolver{eff: adminapi.EffectiveUpstream{
		Endpoint: upstream.Endpoint{URL: srv.URL, APIKey: upstream.NewSecret("k"), Timeout: 5 * time.Second},
		Source:   "db",
	}}
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{}, res)
	rec := do(r, http.MethodPost, "/api/upstreams/systemone/test", `{}`)
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Test struct {
			Outcome string `json:"outcome"`
			Status  int    `json:"status"`
			Message string `json:"message"`
		} `json:"test"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, 400, body.Test.Status)
	// 诊断信息必须包含上游错误体摘要，而不只是状态码。
	assert.Contains(t, body.Test.Message, "model not found", "应含上游错误体摘要，便于定位")
}

func TestUpstream仓储错误映射500(t *testing.T) {
	r := newAPI(&fakeKeys{err: errors.New("db down")}, &fakeUpstreamStore{}, fakeResolver{})
	rec := do(r, http.MethodGet, "/api/api-keys", "")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "db down", "内部错误细节不外泄")
}
