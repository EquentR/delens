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

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/callerkey"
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
	return f.CreateWithPolicyGroup(context.Background(), hash, encrypted, name, by, nil)
}
func (f *fakeKeys) CreateWithPolicyGroup(_ context.Context, hash, encrypted []byte, name string, by int64, policyGroupID *int64) (store.APIKey, error) {
	f.lastEncrypted = encrypted
	if f.err != nil {
		return store.APIKey{}, f.err
	}
	k := store.APIKey{ID: int64(len(f.created) + 1), Name: name, Status: store.APIKeyActive, PolicyGroupID: policyGroupID}
	f.created = append(f.created, k)
	return k, nil
}
func (f *fakeKeys) List(context.Context) ([]store.APIKey, error) { return f.list, f.err }
func (f *fakeKeys) SetPolicyGroup(_ context.Context, id int64, policyGroupID *int64) (store.APIKey, error) {
	if f.err != nil {
		return store.APIKey{}, f.err
	}
	if id == 999 {
		return store.APIKey{}, store.ErrAPIKeyNotFound
	}
	return store.APIKey{ID: id, Name: "业务A", Status: store.APIKeyActive, PolicyGroupID: policyGroupID}, nil
}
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
	effective     []store.EffectiveUpstreamAccount
	createdInputs []store.UpstreamAccountInput
	updatedInputs []store.UpstreamAccountInput
	err           error
	createErr     error
	updateErr     error
}

func (f *fakeUpstreamStore) List(context.Context) ([]store.UpstreamAccount, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([]store.UpstreamAccount, len(f.effective))
	for i, item := range f.effective {
		out[i] = item.UpstreamAccount
	}
	return out, nil
}

func (f *fakeUpstreamStore) Get(_ context.Context, id int64) (store.UpstreamAccount, error) {
	eff, err := f.EffectiveAccount(context.Background(), id)
	return eff.UpstreamAccount, err
}

func (f *fakeUpstreamStore) EffectiveAccount(_ context.Context, id int64) (store.EffectiveUpstreamAccount, error) {
	if f.err != nil {
		return store.EffectiveUpstreamAccount{}, f.err
	}
	for _, item := range f.effective {
		if item.ID == id {
			return item, nil
		}
	}
	return store.EffectiveUpstreamAccount{}, store.ErrUpstreamAccountNotFound
}

func (f *fakeUpstreamStore) Create(_ context.Context, in store.UpstreamAccountInput) (store.UpstreamAccount, error) {
	if f.createErr != nil {
		return store.UpstreamAccount{}, f.createErr
	}
	if f.err != nil {
		return store.UpstreamAccount{}, f.err
	}
	f.createdInputs = append(f.createdInputs, in)
	cred := ""
	if in.Credential != nil {
		cred = *in.Credential
	}
	acc := store.UpstreamAccount{
		ID: int64(len(f.effective) + 1), Protocol: string(in.Protocol), Name: in.Name, BaseURL: in.BaseURL,
		TimeoutMS: in.TimeoutMS, Model: in.Model, Priority: in.Priority, Weight: in.Weight, Enabled: in.Enabled,
		HasCredential: cred != "",
	}
	f.effective = append(f.effective, store.EffectiveUpstreamAccount{UpstreamAccount: acc, Credential: cred})
	return acc, nil
}

func (f *fakeUpstreamStore) Update(_ context.Context, id int64, in store.UpstreamAccountInput) (store.UpstreamAccount, error) {
	if f.updateErr != nil {
		return store.UpstreamAccount{}, f.updateErr
	}
	if f.err != nil {
		return store.UpstreamAccount{}, f.err
	}
	for i := range f.effective {
		if f.effective[i].ID == id {
			if in.Protocol != "" && string(in.Protocol) != f.effective[i].Protocol {
				return store.UpstreamAccount{}, store.ErrUpstreamProtocolMismatch
			}
			f.updatedInputs = append(f.updatedInputs, in)
			f.effective[i].Name = in.Name
			f.effective[i].BaseURL = in.BaseURL
			f.effective[i].TimeoutMS = in.TimeoutMS
			f.effective[i].Model = in.Model
			f.effective[i].Priority = in.Priority
			f.effective[i].Weight = in.Weight
			f.effective[i].Enabled = in.Enabled
			if in.Credential != nil {
				f.effective[i].Credential = *in.Credential
				f.effective[i].HasCredential = *in.Credential != ""
			}
			return f.effective[i].UpstreamAccount, nil
		}
	}
	return store.UpstreamAccount{}, store.ErrUpstreamAccountNotFound
}

func (f *fakeUpstreamStore) SetEnabled(_ context.Context, id int64, enabled bool) (store.UpstreamAccount, error) {
	if f.err != nil {
		return store.UpstreamAccount{}, f.err
	}
	for i := range f.effective {
		if f.effective[i].ID == id {
			f.effective[i].Enabled = enabled
			return f.effective[i].UpstreamAccount, nil
		}
	}
	return store.UpstreamAccount{}, store.ErrUpstreamAccountNotFound
}

func (f *fakeUpstreamStore) Delete(_ context.Context, id int64) error {
	if f.err != nil {
		return f.err
	}
	for i := range f.effective {
		if f.effective[i].ID == id {
			f.effective = append(f.effective[:i], f.effective[i+1:]...)
			return nil
		}
	}
	return store.ErrUpstreamAccountNotFound
}

type fakePoolStatus struct {
	statuses []upstream.AccountStatus
}

func (f fakePoolStatus) PoolStatus() []upstream.AccountStatus { return f.statuses }

// testAppKey 是测试用的 32 字节应用密钥（非真实凭证）。
var testAppKey = []byte("0123456789abcdef0123456789abcdef")

func newAPI(keys keyStoreT, ups *fakeUpstreamStore) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := adminapi.New(adminapi.Deps{Auth: fakeAuthz{}, Keys: keys, Upstream: ups, AppKey: testAppKey})
	api.Mount(r)
	return r
}

type keyStoreT = interface {
	CreateWithPolicyGroup(context.Context, []byte, []byte, string, int64, *int64) (store.APIKey, error)
	List(context.Context) ([]store.APIKey, error)
	SetPolicyGroup(context.Context, int64, *int64) (store.APIKey, error)
	Disable(context.Context, int64) (store.APIKey, error)
	Enable(context.Context, int64) (store.APIKey, error)
	Delete(context.Context, int64) error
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
	r := newAPI(keys, &fakeUpstreamStore{})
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
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{})
	rec := do(r, http.MethodPost, "/api/api-keys", `{"name":"`+strings.Repeat("x", 200)+`"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestListKeys不含密钥材料(t *testing.T) {
	keys := &fakeKeys{list: []store.APIKey{{ID: 1, Name: "a", Status: "active"}}}
	r := newAPI(keys, &fakeUpstreamStore{})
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
	r := newAPI(keys, &fakeUpstreamStore{})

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
	r := newAPI(keys, &fakeUpstreamStore{})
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
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{})
	rec := do(r, http.MethodPost, "/api/api-keys/999/disable", `{}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDisableKey成功(t *testing.T) {
	r := newAPI(&fakeKeys{}, &fakeUpstreamStore{})
	rec := do(r, http.MethodPost, "/api/api-keys/3/disable", `{}`)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "disabled")
}

func TestUpstream仓储错误映射500(t *testing.T) {
	r := newAPI(&fakeKeys{err: errors.New("db down")}, &fakeUpstreamStore{})
	rec := do(r, http.MethodGet, "/api/api-keys", "")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "db down", "内部错误细节不外泄")
}
