package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	Endpoint upstream.Endpoint
	Timeout  time.Duration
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
			TimeoutMS:     int(eff.Timeout / time.Millisecond),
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
	if req.Credential != nil && *req.Credential != "" && hasControlOrSpace(*req.Credential) {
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

	var endpoint upstream.Endpoint
	var timeoutMs int
	var defaultModel string

	// 策略：前端提供的参数优先，否则使用已保存配置
	// 对于凭证的特殊处理：只有前端明确提供了新值才使用，否则用已保存的
	if testReq.BaseURL != "" {
		// 前端提供了地址，进行验证并使用
		if !validHTTPURL(testReq.BaseURL) {
			apiError(c, http.StatusBadRequest, "invalid_request", "上游地址必须是带主机的 http:// 或 https:// 地址")
			return
		}
		// 添加协议路径（例如 https://api.example.com/v1 -> https://api.example.com/v1/systemone）
		baseURL := strings.TrimRight(testReq.BaseURL, "/")
		endpoint.URL = baseURL + "/" + string(protocol)
	} else if eff.Endpoint.URL != "" {
		// 使用已保存的地址
		endpoint.URL = eff.Endpoint.URL
	} else {
		// 未配置
		c.JSON(http.StatusOK, gin.H{"test": testResult{Outcome: "not_configured", Message: "该协议尚未配置上游"}})
		return
	}

	// 超时处理
	if testReq.TimeoutMS > 0 {
		if testReq.TimeoutMS < 0 || testReq.TimeoutMS > 120000 {
			apiError(c, http.StatusBadRequest, "invalid_request", "超时必须在 0–120000 毫秒之间")
			return
		}
		timeoutMs = testReq.TimeoutMS
	} else {
		timeoutMs = int(eff.Timeout / time.Millisecond)
		if timeoutMs <= 0 {
			timeoutMs = 10000
		}
	}

	// 默认模型处理
	if testReq.DefaultModel != "" {
		defaultModel = strings.TrimSpace(testReq.DefaultModel)
	} else {
		defaultModel = eff.DefaultModel
	}

	// 凭证处理：特殊逻辑
	// 只有当前端明确提供了凭证值（包括设置为空以清除）时，才使用前端的
	// 否则使用已保存的凭证
	if testReq.Credential != nil {
		// 前端提供了凭证字段（可能是空字符串表示清除）
		if *testReq.Credential != "" {
			// 验证凭证格式
			if hasControlOrSpace(*testReq.Credential) {
				apiError(c, http.StatusBadRequest, "invalid_request", "凭证含有空白或控制字符")
				return
			}
			endpoint.APIKey = upstream.NewSecret(*testReq.Credential)
		}
		// 如果是空字符串，endpoint.APIKey 保持为默认值（零值），稍后会被当作空凭证处理
	} else {
		// 前端未提供凭证字段，使用已保存的
		endpoint.APIKey = eff.Endpoint.APIKey
	}

	timeout := time.Duration(timeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if timeout > 15*time.Second {
		timeout = 15 * time.Second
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
				res = testResult{Outcome: "auth_rejected", Status: ue.StatusCode, Message: "上游拒绝了凭证（401/403）"}
			case upstream.KindStatus4xx:
				// 4xx 除 405 外说明连通且鉴权通过（合成 body 本身不合法属预期）。
				// 405 Method Not Allowed 通常表示 URL 路径错误。
				if ue.StatusCode == 405 {
					res = testResult{Outcome: "http_error", Status: ue.StatusCode, Message: "上游返回 405 Method Not Allowed，请检查 URL 路径是否正确"}
				} else {
					res = testResult{Outcome: "reachable", Status: ue.StatusCode, Message: "上游可达（返回调用方错误，属预期的探测响应）"}
				}
			case upstream.KindTimeout:
				res = testResult{Outcome: "network_error", Message: "连接上游超时"}
			case upstream.KindNetwork:
				res = testResult{Outcome: "network_error", Message: "无法连接上游"}
			case upstream.KindNotConfigured:
				res = testResult{Outcome: "not_configured", Message: "该协议尚未配置上游"}
			default:
				res = testResult{Outcome: "http_error", Status: ue.StatusCode, Message: "上游返回错误"}
			}
		} else {
			res = testResult{Outcome: "network_error", Message: "无法连接上游"}
		}
	}
	c.JSON(http.StatusOK, gin.H{"test": res})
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

func validHTTPURL(s string) bool {
	if !(strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")) {
		return false
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(s, "http://"), "https://")
	slash := strings.IndexByte(rest, '/')
	host := rest
	if slash >= 0 {
		host = rest[:slash]
	}
	return host != "" && !strings.ContainsAny(host, " \t\r\n@")
}

func hasControlOrSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] == 0x7f {
			return true
		}
	}
	return false
}
