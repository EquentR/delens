package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/upstream"
)

// UpstreamResolver 解析协议的生效上游端点（环境变量优先于数据库）。
// 由装配层实现。返回的 Endpoint 含解密后的凭证；调用方不得回显。
type UpstreamResolver interface {
	// Resolve 返回生效端点与来源（"env" / "db" / "none"）。
	Resolve(ctx context.Context, protocol domain.Protocol) (EffectiveUpstream, error)
}

// EffectiveUpstream 是一个协议的生效上游配置。
type EffectiveUpstream struct {
	// Endpoint 是生效端点；其 Timeout 字段是超时的唯一来源（不再单独冗余携带）。
	Endpoint upstream.Endpoint
	// DefaultModel 是默认模型名，用于连接测试构造形式上合法的探测请求。
	DefaultModel string
	// Source 是配置来源：env（环境变量覆盖）、db（数据库）或 none（未配置）。
	Source string
	// DBConfigured 表示数据库中是否存在该协议的配置行（无论是否被 env 覆盖）。
	DBConfigured bool
}

var protocols = []domain.Protocol{domain.ProtocolSystemOne, domain.ProtocolDecisions}

type upstreamView struct {
	Protocol      string `json:"protocol"`
	BaseURL       string `json:"base_url"`
	TimeoutMS     int    `json:"timeout_ms"`
	DefaultModel  string `json:"default_model"`
	HasCredential bool   `json:"has_credential"`
	Source        string `json:"source"`
	// EnvOverridden 表示数据库配置存在但被环境变量覆盖（界面只读展示）。
	EnvOverridden bool `json:"env_overridden"`
}

func (a *API) handleListUpstreams(c *gin.Context) {
	out := make([]upstreamView, 0, len(protocols))
	for _, p := range protocols {
		eff, err := a.resolver.Resolve(c.Request.Context(), p)
		if err != nil {
			a.internalError(c, err)
			return
		}
		v := upstreamView{
			Protocol:      string(p),
			BaseURL:       eff.Endpoint.URL,
			DefaultModel:  eff.DefaultModel,
			HasCredential: !eff.Endpoint.APIKey.IsEmpty(),
			Source:        eff.Source,
			TimeoutMS:     int(eff.Endpoint.Timeout / time.Millisecond),
		}
		if eff.Source == "env" && eff.DBConfigured {
			v.EnvOverridden = true
		}
		out = append(out, v)
	}
	c.JSON(http.StatusOK, gin.H{"upstreams": out})
}

type putUpstreamRequest struct {
	BaseURL      string  `json:"base_url"`
	TimeoutMS    int     `json:"timeout_ms"`
	DefaultModel string  `json:"default_model"`
	Credential   *string `json:"credential"`
}

func (a *API) handlePutUpstream(c *gin.Context) {
	protocol, ok := parseProtocol(c)
	if !ok {
		return
	}
	var req putUpstreamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	if strings.TrimSpace(req.BaseURL) == "" {
		apiError(c, http.StatusBadRequest, "invalid_request", "上游地址不能为空")
		return
	}
	if !validHTTPURL(req.BaseURL) {
		apiError(c, http.StatusBadRequest, "invalid_request", "上游地址必须是带主机的 http:// 或 https:// 地址")
		return
	}
	if req.TimeoutMS < 0 || req.TimeoutMS > 120000 {
		apiError(c, http.StatusBadRequest, "invalid_request", "超时必须在 0–120000 毫秒之间")
		return
	}
	if req.Credential != nil && *req.Credential != "" && upstream.HasControlOrSpace(*req.Credential) {
		apiError(c, http.StatusBadRequest, "invalid_request", "凭证含有空白或控制字符")
		return
	}
	if err := a.upstream.Upsert(c.Request.Context(), protocol, store.UpsertInput{
		BaseURL: req.BaseURL, TimeoutMS: req.TimeoutMS, DefaultModel: strings.TrimSpace(req.DefaultModel), Credential: req.Credential,
	}); err != nil {
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"protocol": string(protocol), "saved": true})
}

// testResult 是连接测试的脱敏诊断。不含响应原文与地址以外的敏感信息。
type testResult struct {
	Outcome string `json:"outcome"` // reachable / auth_rejected / http_error / network_error / not_configured / invalid_config
	Status  int    `json:"status,omitempty"`
	Message string `json:"message"`
}

// testUpstreamRequest 是连接测试的请求体。
// 支持前端发送表单中的参数进行临时测试（无需先保存）。
type testUpstreamRequest struct {
	BaseURL      string  `json:"base_url"`
	TimeoutMS    int     `json:"timeout_ms"`
	DefaultModel string  `json:"default_model"`
	Credential   *string `json:"credential"`
}

// mergeTestParams 合并连接测试参数：前端显式提供的优先，缺失的回落到已保存配置。
// 凭证三态：nil（未提供）用已保存；指向空串清除；指向非空替换。
// 返回的端点 URL 已经规范化（完整地址语义，仅去尾斜杠）；超时钳制在 (0, 15s]。
// 前端输入非法时返回错误（信息面向管理员，不含凭证取值）。
func mergeTestParams(req testUpstreamRequest, eff EffectiveUpstream, protocol domain.Protocol) (upstream.Endpoint, time.Duration, string, error) {
	var endpoint upstream.Endpoint

	// 地址：前端优先（经规范化）；否则用已保存（resolver 已规范化）。
	if req.BaseURL != "" {
		if !validHTTPURL(req.BaseURL) {
			return endpoint, 0, "", fmt.Errorf("上游地址必须是带主机的 http:// 或 https:// 地址")
		}
		endpoint.URL = upstream.EndpointURL(req.BaseURL, protocol)
	} else {
		endpoint.URL = eff.Endpoint.URL
	}

	// 超时：前端优先，其次已保存，兜底 10s；越界拒绝；连接测试钳制到 15s。
	timeoutMS := req.TimeoutMS
	if timeoutMS < 0 || timeoutMS > 120000 {
		return endpoint, 0, "", fmt.Errorf("超时必须在 0–120000 毫秒之间")
	}
	if timeoutMS <= 0 {
		timeoutMS = int(eff.Endpoint.Timeout / time.Millisecond)
	}
	if timeoutMS <= 0 {
		timeoutMS = 10000
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	if timeout > 15*time.Second {
		timeout = 15 * time.Second
	}

	// 默认模型：前端优先，其次已保存。
	model := eff.DefaultModel
	if req.DefaultModel != "" {
		model = strings.TrimSpace(req.DefaultModel)
	}

	// 凭证三态。
	if req.Credential != nil {
		if *req.Credential != "" {
			if upstream.HasControlOrSpace(*req.Credential) {
				return endpoint, 0, "", fmt.Errorf("凭证含有空白或控制字符")
			}
			endpoint.APIKey = upstream.NewSecret(*req.Credential)
		}
		// 空串：清除（APIKey 保持零值）。
	} else {
		endpoint.APIKey = eff.Endpoint.APIKey
	}

	return endpoint, timeout, model, nil
}

func (a *API) handleTestUpstream(c *gin.Context) {
	protocol, ok := parseProtocol(c)
	if !ok {
		return
	}

	// 先获取已保存的配置
	eff, err := a.resolver.Resolve(c.Request.Context(), protocol)
	if err != nil {
		a.internalError(c, err)
		return
	}

	// 尝试从请求体解析前端发来的测试参数
	var testReq testUpstreamRequest
	c.ShouldBindJSON(&testReq)

	endpoint, timeout, defaultModel, err := mergeTestParams(testReq, eff, protocol)
	if err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if endpoint.URL == "" {
		c.JSON(http.StatusOK, gin.H{"test": testResult{Outcome: "not_configured", Message: "该协议尚未配置上游"}})
		return
	}

	// 创建 upstream client 进行测试。允许空凭证（会在上游 401 时诊断）。
	client, err := upstream.New(upstream.Config{
		Endpoints:        map[domain.Protocol]upstream.Endpoint{protocol: endpoint},
		Timeout:          timeout,
		MaxResponseBytes: 64 << 10,
	}, nil)
	if err != nil {
		// 如果错误是凭证缺失（临时测试时允许），继续尝试；其他错误才返回 invalid_config
		if strings.Contains(err.Error(), "缺少上游凭证") {
			// 强制创建 endpoint，使用 upstream.NewSecret("") 以绕过验证
			// 这样凭证为空也能发出请求，从而收到 401 错误诊断
			client, err = upstream.New(upstream.Config{
				Endpoints: map[domain.Protocol]upstream.Endpoint{
					protocol: {
						URL:    endpoint.URL,
						APIKey: upstream.NewSecret(""), // 允许空凭证进行测试
					},
				},
				Timeout:          timeout,
				MaxResponseBytes: 64 << 10,
			}, nil)
			if err != nil {
				c.JSON(http.StatusOK, gin.H{"test": testResult{Outcome: "invalid_config", Message: "上游配置无效"}})
				return
			}
		} else {
			c.JSON(http.StatusOK, gin.H{"test": testResult{Outcome: "invalid_config", Message: "上游配置无效"}})
			return
		}
	}

	// 探测请求：用配置的默认模型名构造形式上符合协议的请求体，才能真正验证上游是否接受请求
	//（空 body 必然被上游当非法请求，只能验证 TCP 连通）。不解析业务结果，不记入审计（ADR-0009）。
	probe := probeBody(protocol, defaultModel)
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	resp, err := client.Do(ctx, protocol, probe, upstream.Meta{})
	res := testResult{}
	if err == nil {
		res = testResult{Outcome: "reachable", Status: resp.StatusCode, Message: "上游可达"}
	} else {
		var ue *upstream.Error
		if errors.As(err, &ue) {
			res.Status = ue.StatusCode
			switch ue.Kind {
			case upstream.KindAuth:
				res = testResult{Outcome: "auth_rejected", Status: ue.StatusCode, Message: authDiagnostic(ue, resp)}
			case upstream.KindStatus4xx:
				// 4xx 错误都表示有问题（认证除外），不能视为"可达"。
				// 消息含状态码与上游错误体摘要——连接测试是管理员交互式诊断，
				// 只回显给配置者本人，上游错误文本不含调用方敏感数据。
				res = testResult{Outcome: "http_error", Status: ue.StatusCode, Message: httpDiagnostic(endpoint.URL, ue, resp)}
			case upstream.KindTimeout:
				res = testResult{Outcome: "network_error", Message: fmt.Sprintf("连接上游超时（%s）", endpoint.URL)}
			case upstream.KindNetwork:
				res = testResult{Outcome: "network_error", Message: fmt.Sprintf("无法连接上游（%s）", endpoint.URL)}
			case upstream.KindNotConfigured:
				res = testResult{Outcome: "not_configured", Message: "该协议尚未配置上游"}
			default:
				res = testResult{Outcome: "http_error", Status: ue.StatusCode, Message: httpDiagnostic(endpoint.URL, ue, resp)}
			}
		} else {
			res = testResult{Outcome: "network_error", Message: fmt.Sprintf("无法连接上游（%s）", endpoint.URL)}
		}
	}
	c.JSON(http.StatusOK, gin.H{"test": res})
}

// bodyExcerpt 截取响应体前 limit 字节作为诊断摘要；压缩空白便于单行展示。
// 上游错误体是上游服务对自己错误响应的描述，不含 DeLens 调用方数据。
func bodyExcerpt(body []byte, limit int) string {
	s := strings.Join(strings.Fields(string(body)), " ")
	if len(s) > limit {
		return s[:limit] + "…"
	}
	return s
}

// httpDiagnostic 构造 HTTP 层失败的诊断消息：状态码 + 请求地址 + 响应体摘要。
func httpDiagnostic(reqURL string, ue *upstream.Error, resp upstream.Response) string {
	msg := fmt.Sprintf("上游返回 HTTP %d（%s）", ue.StatusCode, reqURL)
	if excerpt := bodyExcerpt(resp.Body, 200); excerpt != "" {
		msg += "：" + excerpt
	}
	return msg
}

// authDiagnostic 构造凭证被拒绝的诊断消息：401/403 通常意味着凭证错误，
// 但上游路径错误也可能伪装成 401（部分网关对未知路径返回 401），附上响应体摘要辅助分辨。
func authDiagnostic(ue *upstream.Error, resp upstream.Response) string {
	msg := fmt.Sprintf("上游拒绝了凭证（HTTP %d）", ue.StatusCode)
	if excerpt := bodyExcerpt(resp.Body, 200); excerpt != "" {
		msg += "：" + excerpt
	}
	return msg
}

func parseProtocol(c *gin.Context) (domain.Protocol, bool) {
	p := domain.Protocol(c.Param("protocol"))
	for _, valid := range protocols {
		if p == valid {
			return p, true
		}
	}
	apiError(c, http.StatusBadRequest, "invalid_request", "未知的协议")
	return "", false
}

// probeBody 构造连接测试的探测请求体：形式上符合协议（含必填的 model 字段），
// 内容是无意义的占位文本。model 为空时退化为不含业务意义的最小请求。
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

// validHTTPURL 校验上游 base 地址：必须是带主机的 http(s) 地址且不含内嵌凭证。
// url.Parse 已拒绝非法端口（非数字端口解析即失败），这里只需校验 scheme、主机与凭证。
func validHTTPURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return u.User == nil
}
