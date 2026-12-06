package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/upstream"
)

const (
	maxUpstreamTimeoutMS = 120_000
	maxProbeTimeout      = 15 * time.Second
)

var protocols = []domain.Protocol{domain.ProtocolSystemOne, domain.ProtocolDecisions}

type upstreamBreakerResp struct {
	State               string     `json:"state"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	OpenUntil           *time.Time `json:"open_until,omitempty"`
	LastErrorKind       string     `json:"last_error_kind,omitempty"`
}

type upstreamAccountResp struct {
	ID            int64                `json:"id"`
	Protocol      string               `json:"protocol"`
	Name          string               `json:"name"`
	BaseURL       string               `json:"base_url"`
	TimeoutMS     int                  `json:"timeout_ms"`
	Model         string               `json:"model"`
	Priority      int                  `json:"priority"`
	Weight        int                  `json:"weight"`
	Enabled       bool                 `json:"enabled"`
	HasCredential bool                 `json:"has_credential"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
	Breaker       *upstreamBreakerResp `json:"breaker,omitempty"`
}

type upstreamAccountReq struct {
	Protocol   string  `json:"protocol"`
	Name       string  `json:"name"`
	BaseURL    string  `json:"base_url"`
	TimeoutMS  int     `json:"timeout_ms"`
	Model      string  `json:"model"`
	Priority   int     `json:"priority"`
	Weight     *int    `json:"weight"`
	Enabled    *bool   `json:"enabled"`
	Credential *string `json:"credential"`
}

type testAccountReq struct {
	Protocol   string  `json:"protocol"`
	BaseURL    *string `json:"base_url"`
	TimeoutMS  *int    `json:"timeout_ms"`
	Model      *string `json:"model"`
	Credential *string `json:"credential"`
}

func (a *API) requireUpstreamStore(c *gin.Context) bool {
	if a.upstream == nil {
		apiError(c, http.StatusServiceUnavailable, "not_configured", "上游账号存储未初始化")
		return false
	}
	return true
}

func (a *API) breakerMap() map[int64]upstream.AccountStatus {
	if a.upstreamPool == nil {
		return nil
	}
	statuses := a.upstreamPool.PoolStatus()
	m := make(map[int64]upstream.AccountStatus, len(statuses))
	for _, s := range statuses {
		m[s.ID] = s
	}
	return m
}

func accountToResp(acc store.UpstreamAccount, breakers map[int64]upstream.AccountStatus) upstreamAccountResp {
	resp := upstreamAccountResp{
		ID:            acc.ID,
		Protocol:      acc.Protocol,
		Name:          acc.Name,
		BaseURL:       acc.BaseURL,
		TimeoutMS:     acc.TimeoutMS,
		Model:         acc.Model,
		Priority:      acc.Priority,
		Weight:        acc.Weight,
		Enabled:       acc.Enabled,
		HasCredential: acc.HasCredential,
		CreatedAt:     acc.CreatedAt,
		UpdatedAt:     acc.UpdatedAt,
	}
	if st, ok := breakers[acc.ID]; ok {
		resp.Breaker = &upstreamBreakerResp{
			State:               string(st.State),
			ConsecutiveFailures: st.ConsecutiveFailures,
			OpenUntil:           st.OpenUntil,
			LastErrorKind:       string(st.LastErrorKind),
		}
	}
	return resp
}

func (a *API) handleListUpstreams(c *gin.Context) {
	if !a.requireUpstreamStore(c) {
		return
	}
	list, err := a.upstream.List(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	breakers := a.breakerMap()
	accounts := make([]upstreamAccountResp, len(list))
	for i, acc := range list {
		accounts[i] = accountToResp(acc, breakers)
	}
	c.JSON(http.StatusOK, gin.H{"accounts": accounts})
}

func validateTimeoutMS(c *gin.Context, ms int) bool {
	if ms < 0 || ms > maxUpstreamTimeoutMS {
		apiError(c, http.StatusBadRequest, "invalid_request", fmt.Sprintf("timeout_ms 必须在 0 到 %d 之间", maxUpstreamTimeoutMS))
		return false
	}
	return true
}

func validateModel(c *gin.Context, raw string) (string, bool) {
	model := strings.TrimSpace(raw)
	if len([]rune(model)) > 200 {
		apiError(c, http.StatusBadRequest, "invalid_request", "模型名过长（最多 200 字符）")
		return "", false
	}
	return model, true
}

func validateCredentialInput(c *gin.Context, cred *string) bool {
	if cred != nil && *cred != "" && upstream.HasControlOrSpace(*cred) {
		apiError(c, http.StatusBadRequest, "invalid_request", "上游凭证不能包含空白或控制字符")
		return false
	}
	return true
}

func parseUpstreamAccountReq(c *gin.Context, requireProtocol bool) (store.UpstreamAccountInput, bool) {
	var req upstreamAccountReq
	if err := c.ShouldBindJSON(&req); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return store.UpstreamAccountInput{}, false
	}
	var p domain.Protocol
	if requireProtocol || strings.TrimSpace(req.Protocol) != "" {
		parsed, ok := parseProtocol(req.Protocol)
		if !ok {
			apiError(c, http.StatusBadRequest, "invalid_request", "协议必须是 systemone 或 decisions")
			return store.UpstreamAccountInput{}, false
		}
		p = parsed
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 100 {
		apiError(c, http.StatusBadRequest, "invalid_request", "账号名称不能为空且不超过 100 字")
		return store.UpstreamAccountInput{}, false
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	if !validHTTPURL(baseURL) {
		apiError(c, http.StatusBadRequest, "invalid_request", "上游地址必须是 http(s) 绝对 URL 且不能包含用户名密码")
		return store.UpstreamAccountInput{}, false
	}
	if !validateTimeoutMS(c, req.TimeoutMS) {
		return store.UpstreamAccountInput{}, false
	}
	model, ok := validateModel(c, req.Model)
	if !ok {
		return store.UpstreamAccountInput{}, false
	}
	weight := 1
	if req.Weight != nil {
		weight = *req.Weight
		if weight < 1 || weight > 1000 {
			apiError(c, http.StatusBadRequest, "invalid_request", "weight 必须在 1 到 1000 之间")
			return store.UpstreamAccountInput{}, false
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if !validateCredentialInput(c, req.Credential) {
		return store.UpstreamAccountInput{}, false
	}
	return store.UpstreamAccountInput{
		Protocol:   p,
		Name:       name,
		BaseURL:    baseURL,
		TimeoutMS:  req.TimeoutMS,
		Model:      model,
		Priority:   req.Priority,
		Weight:     weight,
		Enabled:    enabled,
		Credential: req.Credential,
	}, true
}

func (a *API) handleCreateUpstream(c *gin.Context) {
	if !a.requireUpstreamStore(c) {
		return
	}
	in, ok := parseUpstreamAccountReq(c, true)
	if !ok {
		return
	}
	acc, err := a.upstream.Create(c.Request.Context(), in)
	if err != nil {
		if errors.Is(err, store.ErrUpstreamAccountNameExists) {
			apiError(c, http.StatusConflict, "name_conflict", "同一协议下已存在同名上游账号")
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"account": accountToResp(acc, a.breakerMap())})
}

func (a *API) handleUpdateUpstream(c *gin.Context) {
	if !a.requireUpstreamStore(c) {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	in, ok := parseUpstreamAccountReq(c, false)
	if !ok {
		return
	}
	acc, err := a.upstream.Update(c.Request.Context(), id, in)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrUpstreamAccountNotFound):
			apiError(c, http.StatusNotFound, "not_found", "上游账号不存在")
		case errors.Is(err, store.ErrUpstreamProtocolMismatch):
			apiError(c, http.StatusBadRequest, "invalid_request", "不允许跨协议修改上游账号")
		case errors.Is(err, store.ErrUpstreamAccountNameExists):
			apiError(c, http.StatusConflict, "name_conflict", "同一协议下已存在同名上游账号")
		default:
			a.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": accountToResp(acc, a.breakerMap())})
}

func (a *API) handleEnableUpstream(c *gin.Context)  { a.setUpstreamEnabled(c, true) }
func (a *API) handleDisableUpstream(c *gin.Context) { a.setUpstreamEnabled(c, false) }

func (a *API) setUpstreamEnabled(c *gin.Context, enabled bool) {
	if !a.requireUpstreamStore(c) {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	acc, err := a.upstream.SetEnabled(c.Request.Context(), id, enabled)
	if err != nil {
		if errors.Is(err, store.ErrUpstreamAccountNotFound) {
			apiError(c, http.StatusNotFound, "not_found", "上游账号不存在")
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": accountToResp(acc, a.breakerMap())})
}

func (a *API) handleDeleteUpstream(c *gin.Context) {
	if !a.requireUpstreamStore(c) {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	err := a.upstream.Delete(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrUpstreamAccountNotFound) {
			apiError(c, http.StatusNotFound, "not_found", "上游账号不存在")
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (a *API) handleTestSavedUpstream(c *gin.Context) {
	if !a.requireUpstreamStore(c) {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	eff, err := a.upstream.EffectiveAccount(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrUpstreamAccountNotFound) {
			apiError(c, http.StatusNotFound, "not_found", "上游账号不存在")
			return
		}
		a.internalError(c, err)
		return
	}
	var req testAccountReq
	if err := bindOptionalJSON(c, &req); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "测试参数格式无效")
		return
	}

	proto := domain.Protocol(eff.Protocol)
	baseURL := eff.BaseURL
	if req.BaseURL != nil {
		trimmed := strings.TrimSpace(*req.BaseURL)
		if !validHTTPURL(trimmed) {
			apiError(c, http.StatusBadRequest, "invalid_request", "测试地址无效")
			return
		}
		baseURL = trimmed
	}
	timeoutMS := eff.TimeoutMS
	if req.TimeoutMS != nil {
		if !validateTimeoutMS(c, *req.TimeoutMS) {
			return
		}
		timeoutMS = *req.TimeoutMS
	}
	model := eff.Model
	if req.Model != nil {
		validated, ok := validateModel(c, *req.Model)
		if !ok {
			return
		}
		model = validated
	}
	cred := eff.Credential
	if req.Credential != nil {
		if !validateCredentialInput(c, req.Credential) {
			return
		}
		cred = *req.Credential
	}

	if strings.TrimSpace(baseURL) == "" {
		c.JSON(http.StatusOK, gin.H{"test": gin.H{
			"outcome": "not_configured",
			"message": "尚未配置上游地址，请先填写上游地址",
		}})
		return
	}

	a.runTestProbe(c, proto, baseURL, cred, model, timeoutMS)
}

func (a *API) handleTestDraftUpstream(c *gin.Context) {
	var req testAccountReq
	if err := c.ShouldBindJSON(&req); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "测试参数格式无效")
		return
	}
	p, ok := parseProtocol(req.Protocol)
	if !ok {
		apiError(c, http.StatusBadRequest, "invalid_request", "协议必须是 systemone 或 decisions")
		return
	}
	baseURL := ""
	if req.BaseURL != nil {
		baseURL = strings.TrimSpace(*req.BaseURL)
	}
	if !validHTTPURL(baseURL) {
		apiError(c, http.StatusBadRequest, "invalid_request", "上游地址必须是 http(s) 绝对 URL 且不能包含用户名密码")
		return
	}
	timeoutMS := 0
	if req.TimeoutMS != nil {
		if !validateTimeoutMS(c, *req.TimeoutMS) {
			return
		}
		timeoutMS = *req.TimeoutMS
	}
	model := ""
	if req.Model != nil {
		validated, ok := validateModel(c, *req.Model)
		if !ok {
			return
		}
		model = validated
	}
	if !validateCredentialInput(c, req.Credential) {
		return
	}
	cred := ""
	if req.Credential != nil {
		cred = *req.Credential
	}

	a.runTestProbe(c, p, baseURL, cred, model, timeoutMS)
}

func bindOptionalJSON(c *gin.Context, dst any) error {
	if c.Request.Body == nil || c.Request.ContentLength == 0 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	return json.Unmarshal(data, dst)
}

func (a *API) runTestProbe(c *gin.Context, proto domain.Protocol, baseURL, cred, model string, timeoutMS int) {
	targetURL := upstream.EndpointURL(baseURL, proto)
	defaultTimeout := a.defaultUpstreamTimeout
	if defaultTimeout <= 0 {
		defaultTimeout = 10 * time.Second
	}
	probeTimeout := defaultTimeout
	if timeoutMS > 0 {
		probeTimeout = time.Duration(timeoutMS) * time.Millisecond
	}
	// 管理端连接测试阻塞 HTTP 处理器，上限钳制到 maxProbeTimeout 避免慢上游长时挂起请求。
	if probeTimeout > maxProbeTimeout {
		probeTimeout = maxProbeTimeout
	}

	probeCtx, cancel := context.WithTimeout(c.Request.Context(), probeTimeout)
	defer cancel()

	start := time.Now()
	resp, callErr := upstream.ProbeAccount(probeCtx, upstream.Account{
		Protocol: proto,
		URL:      targetURL,
		APIKey:   upstream.NewSecret(cred),
		Model:    model,
		Timeout:  probeTimeout,
	}, probeBody(proto, model), probeTimeout, 64<<10)
	latencyMS := time.Since(start).Milliseconds()

	if callErr == nil {
		c.JSON(http.StatusOK, gin.H{"test": gin.H{
			"outcome":    "reachable",
			"status":     resp.StatusCode,
			"latency_ms": latencyMS,
			"target_url": targetURL,
			"message":    fmt.Sprintf("连通正常（%d，%dms）", resp.StatusCode, latencyMS),
		}})
		return
	}

	outcome, status, msg := httpDiagnostic(resp, callErr)
	c.JSON(http.StatusOK, gin.H{"test": gin.H{
		"outcome":    outcome,
		"status":     status,
		"latency_ms": latencyMS,
		"target_url": targetURL,
		"message":    msg,
	}})
}

// probeBody 构造连接测试的探测请求体：形式上符合协议（含必填的 model 字段），
// 内容是无意义的占位文本。model 为空时回退为 delens-probe。
func probeBody(protocol domain.Protocol, model string) []byte {
	m := model
	if m == "" {
		m = "delens-probe"
	}
	// 形状对应协议 fixture 的最小合法请求（doc-derived）。占位文本不含敏感信息。
	switch protocol {
	case domain.ProtocolSystemOne:
		b, _ := json.Marshal(map[string]any{
			"model": m,
			"state": "connectivity probe",
			"questions": map[string]any{
				"probe": map[string]any{"type": "noul", "instructions": "Is this a probe?"},
			},
		})
		return b
	case domain.ProtocolDecisions:
		b, _ := json.Marshal(map[string]any{
			"model": m,
			"input": "connectivity probe",
			"questions": []any{
				map[string]any{"type": "predicate", "name": "probe", "instructions": "Is this a probe?"},
			},
		})
		return b
	}
	return []byte(`{}`)
}

func httpDiagnostic(resp upstream.Response, err error) (outcome string, status int, msg string) {
	var ue *upstream.Error
	if !errors.As(err, &ue) {
		return "network_error", 0, "请求失败"
	}
	status = ue.StatusCode
	switch ue.Kind {
	case upstream.KindAuth:
		return "auth_rejected", status, fmt.Sprintf("认证被上游拒绝（HTTP %d）——请检查 API Key 是否有效", status)
	case upstream.KindStatus4xx:
		snippet := bodySnippet(resp.Body, 240)
		if snippet != "" {
			return "http_error", status, fmt.Sprintf("HTTP %d：%s", status, snippet)
		}
		return "http_error", status, fmt.Sprintf("上游返回客户端错误（HTTP %d）——请检查目标地址与模型名", status)
	case upstream.KindStatus429:
		return "http_error", status, "触发上游限流（HTTP 429）——端到端链路可达，建议稍后重试"
	case upstream.KindStatus5xx, upstream.KindUnexpectedStatus:
		return "http_error", status, fmt.Sprintf("上游返回 HTTP %d 错误", status)
	case upstream.KindNotJSON:
		return "http_error", status, fmt.Sprintf("上游返回 HTTP %d 但非 JSON（目标路径可能不是 API 端点）", status)
	case upstream.KindTimeout:
		return "network_error", status, "连接或读取响应超时"
	case upstream.KindOversize:
		return "http_error", status, fmt.Sprintf("HTTP %d 响应体超过上限", status)
	default:
		return "network_error", status, "网络不可达（DNS 失败、连接被拒绝或 TLS 握手失败）"
	}
}

func bodySnippet(body []byte, maxRunes int) string {
	if len(body) == 0 || maxRunes <= 0 {
		return ""
	}
	var b strings.Builder
	runes := 0
	for _, r := range strings.TrimSpace(string(body)) {
		if runes >= maxRunes {
			b.WriteString("...")
			break
		}
		if unicode.IsControl(r) {
			b.WriteRune(' ')
		} else {
			b.WriteRune(r)
		}
		runes++
	}
	return strings.TrimSpace(b.String())
}

func validHTTPURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

func parseProtocol(raw string) (domain.Protocol, bool) {
	switch domain.Protocol(raw) {
	case domain.ProtocolSystemOne:
		return domain.ProtocolSystemOne, true
	case domain.ProtocolDecisions:
		return domain.ProtocolDecisions, true
	default:
		return "", false
	}
}
