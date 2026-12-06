package adminapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
)

type fakePolicyGroups struct {
	items     []store.PolicyGroup
	created   []store.PolicyGroupInput
	updated   []store.PolicyGroupInput
	err       error
	createErr error
	updateErr error
	deleteErr error
}

func (f *fakePolicyGroups) List(context.Context) ([]store.PolicyGroup, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.items, nil
}

func (f *fakePolicyGroups) Create(_ context.Context, in store.PolicyGroupInput) (store.PolicyGroup, error) {
	if f.createErr != nil {
		return store.PolicyGroup{}, f.createErr
	}
	if f.err != nil {
		return store.PolicyGroup{}, f.err
	}
	f.created = append(f.created, in)
	g := store.PolicyGroup{
		ID: int64(len(f.items) + 1), Name: in.Name, Description: in.Description,
		InjectionMode: in.InjectionMode, CategoryCodes: in.CategoryCodes, BlindSampleRate: in.BlindSampleRate,
	}
	f.items = append(f.items, g)
	return g, nil
}

func (f *fakePolicyGroups) Update(_ context.Context, id int64, in store.PolicyGroupInput) (store.PolicyGroup, error) {
	if f.updateErr != nil {
		return store.PolicyGroup{}, f.updateErr
	}
	if f.err != nil {
		return store.PolicyGroup{}, f.err
	}
	for i := range f.items {
		if f.items[i].ID == id {
			f.updated = append(f.updated, in)
			f.items[i].Name = in.Name
			f.items[i].Description = in.Description
			f.items[i].InjectionMode = in.InjectionMode
			f.items[i].CategoryCodes = in.CategoryCodes
			f.items[i].BlindSampleRate = in.BlindSampleRate
			return f.items[i], nil
		}
	}
	return store.PolicyGroup{}, store.ErrPolicyGroupNotFound
}

func (f *fakePolicyGroups) Delete(_ context.Context, id int64) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if f.err != nil {
		return f.err
	}
	for i := range f.items {
		if f.items[i].ID == id {
			f.items = append(f.items[:i], f.items[i+1:]...)
			return nil
		}
	}
	return store.ErrPolicyGroupNotFound
}

func newPolicyGroupAPI(pg *fakePolicyGroups, keys *fakeKeys) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	if keys == nil {
		keys = &fakeKeys{}
	}
	api := adminapi.New(adminapi.Deps{
		Auth:         fakeAuthz{},
		Keys:         keys,
		PolicyGroups: pg,
		Upstream:     &fakeUpstreamStore{},
		AppKey:       testAppKey,
	})
	api.Mount(r)
	return r
}

func TestPolicyGroups_CRUD冲突与引用拦截(t *testing.T) {
	rate := 0.5
	subset := []string{"fraud_risk"}
	pg := &fakePolicyGroups{
		items: []store.PolicyGroup{
			{ID: 1, Name: "默认高敏", InjectionMode: domain.InjectionModeReplace, CategoryCodes: &subset, BlindSampleRate: &rate},
		},
	}
	r := newPolicyGroupAPI(pg, nil)

	// List
	rec := do(r, http.MethodGet, "/api/policy-groups", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"默认高敏"`)
	assert.Contains(t, rec.Body.String(), `"fraud_risk"`)

	// Create 合法
	rec = do(r, http.MethodPost, "/api/policy-groups", `{
		"name":"轻量观察组",
		"description":"仅全局采样率覆盖",
		"injection_mode":"",
		"category_codes":null,
		"blind_sample_rate":0.2
	}`)
	require.Equal(t, http.StatusCreated, rec.Code)
	require.Len(t, pg.created, 1)
	assert.Nil(t, pg.created[0].CategoryCodes)
	require.NotNil(t, pg.created[0].BlindSampleRate)
	assert.InDelta(t, 0.2, *pg.created[0].BlindSampleRate, 1e-9)

	// Create 非法参数 -> 400
	for name, body := range map[string]string{
		"空名":   `{"name":"  "}`,
		"坏模式":  `{"name":"x","injection_mode":"bad"}`,
		"越界采样": `{"name":"x","blind_sample_rate":1.5}`,
		"负采样":  `{"name":"x","blind_sample_rate":-0.1}`,
		"溢出数字": `{"name":"x","blind_sample_rate":1e400}`,
		"空分类项": `{"name":"x","category_codes":[""]}`,
	} {
		rec = do(r, http.MethodPost, "/api/policy-groups", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
	}

	// 未知分类 -> 400
	pg.createErr = &store.ErrPolicyGroupUnknownCategories{Missing: []string{"no_such"}}
	rec = do(r, http.MethodPost, "/api/policy-groups", `{"name":"g","category_codes":["no_such"]}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	pg.createErr = nil

	// 名称冲突 -> 409
	pg.createErr = store.ErrPolicyGroupNameExists
	rec = do(r, http.MethodPost, "/api/policy-groups", `{"name":"默认高敏"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	pg.createErr = nil

	// Update 不存在 -> 404，成功 -> 200
	rec = do(r, http.MethodPut, "/api/policy-groups/999", `{"name":"n"}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	rec = do(r, http.MethodPut, "/api/policy-groups/1", `{"name":"高敏改","injection_mode":"append","category_codes":[]}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, pg.updated[0].CategoryCodes)
	assert.Empty(t, *pg.updated[0].CategoryCodes)

	// Delete 被绑定时 -> 409
	pg.deleteErr = &store.ErrPolicyGroupInUse{Name: "高敏改", KeyNames: []string{"k1"}}
	rec = do(r, http.MethodDelete, "/api/policy-groups/1", "")
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"in_use"`)
	assert.Contains(t, rec.Body.String(), "k1")
	pg.deleteErr = nil

	// Delete 成功 -> 200
	rec = do(r, http.MethodDelete, "/api/policy-groups/1", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"deleted":true`)
}

func TestAPIKeys_创建与绑定策略组及列表展示(t *testing.T) {
	keys := &fakeKeys{}
	r := newPolicyGroupAPI(&fakePolicyGroups{}, keys)

	// 创建时指定非法 policy_group_id <= 0 -> 400
	rec := do(r, http.MethodPost, "/api/api-keys", `{"name":"坏组","policy_group_id":0}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 创建时绑定策略组 5
	rec = do(r, http.MethodPost, "/api/api-keys", `{"name":"业务A","policy_group_id":5}`)
	require.Equal(t, http.StatusCreated, rec.Code)
	var created struct {
		ID            int64  `json:"id"`
		PolicyGroupID *int64 `json:"policy_group_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.NotNil(t, created.PolicyGroupID)
	assert.Equal(t, int64(5), *created.PolicyGroupID)

	// 列表包含 policy_group_id
	keys.list = []store.APIKey{{ID: 1, Name: "业务A", Status: "active", PolicyGroupID: created.PolicyGroupID, PolicyGroupName: "组5"}}
	rec = do(r, http.MethodGet, "/api/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"policy_group_id":5`)
	assert.Contains(t, rec.Body.String(), `"policy_group_name":"组5"`)

	// PUT /api/api-keys/:id/policy-group 解绑为 null
	rec = do(r, http.MethodPut, "/api/api-keys/1/policy-group", `{"policy_group_id":null}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"policy_group_id":null`)

	// 目标策略组不存在 -> 400
	keys.err = store.ErrPolicyGroupNotFound
	rec = do(r, http.MethodPut, "/api/api-keys/1/policy-group", `{"policy_group_id":888}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	keys.err = errors.New("db err")
	rec = do(r, http.MethodPut, "/api/api-keys/1/policy-group", `{"policy_group_id":888}`)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}
