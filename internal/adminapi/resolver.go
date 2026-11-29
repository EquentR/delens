package adminapi

import (
	"context"
	"time"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/upstream"
)

// EnvUpstreamResolver 按"环境变量优先于数据库"解析生效上游端点（ADR-0009）。
//
// 环境变量提供 URL 时整个端点（含凭证）取自环境变量，数据库行被忽略；
// 否则使用数据库配置。未配置时 Source 为 "none"。
//
// 环境变量在启动时读取一次并固化为静态端点集（envEndpoints），解析器不再持有
// 环境变量映射本身——机密与地址的来源在装配层显式合并后传入（阶段 3 配置归一）。
type EnvUpstreamResolver struct {
	store *store.UpstreamStore
	// envEndpoints 是启动时从环境变量（经 YAML 合并）固化的端点，键为协议。
	// 值为零值 Endpoint（URL 为空）表示该协议无 env 覆盖。
	envEndpoints map[domain.Protocol]upstream.Endpoint
	// defaultTimeout 是配置未指定超时（timeout_ms 为 0）时的回退值。
	defaultTimeout time.Duration
}

// NewEnvUpstreamResolver 创建解析器。envEndpoints 是装配层合并后的 env 端点集
// （可为 nil 或缺协议项，表示无 env 覆盖）；store 为 nil 表示纯 env 模式。
func NewEnvUpstreamResolver(s *store.UpstreamStore, envEndpoints map[domain.Protocol]upstream.Endpoint, defaultTimeout time.Duration) *EnvUpstreamResolver {
	if defaultTimeout <= 0 {
		defaultTimeout = 10 * time.Second
	}
	if envEndpoints == nil {
		envEndpoints = map[domain.Protocol]upstream.Endpoint{}
	}
	return &EnvUpstreamResolver{store: s, envEndpoints: envEndpoints, defaultTimeout: defaultTimeout}
}

// Resolve 实现 UpstreamResolver。
func (r *EnvUpstreamResolver) Resolve(ctx context.Context, protocol domain.Protocol) (EffectiveUpstream, error) {
	// 数据库配置是否存在（无论是否被覆盖）。
	var dbEff store.EffectiveEndpoint
	dbErr := error(nil)
	dbConfigured := false
	if r.store != nil {
		dbEff, dbErr = r.store.Effective(ctx, protocol)
		dbConfigured = dbErr == nil
	}

	// 环境变量优先。模型名环境变量不提供：env 覆盖端点时仍沿用数据库中的模型名（若有）。
	// 端点 URL 在装配层已经规范化（完整地址语义），此处直接使用。
	if ep, ok := r.envEndpoints[protocol]; ok && ep.URL != "" {
		timeout := ep.Timeout
		if timeout <= 0 {
			timeout = r.defaultTimeout
		}
		return EffectiveUpstream{
			Endpoint: upstream.Endpoint{
				URL:     ep.URL,
				APIKey:  ep.APIKey,
				Timeout: timeout,
			},
			DefaultModel: dbEff.DefaultModel,
			Source:       "env",
			DBConfigured: dbConfigured,
		}, nil
	}

	if dbConfigured {
		timeout := time.Duration(dbEff.TimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = r.defaultTimeout
		}
		return EffectiveUpstream{
			Endpoint: upstream.Endpoint{
				URL:     upstream.EndpointURL(dbEff.BaseURL, protocol),
				APIKey:  upstream.NewSecret(dbEff.Credential),
				Timeout: timeout,
			},
			DefaultModel: dbEff.DefaultModel,
			Source:       "db",
			DBConfigured: true,
		}, nil
	}

	if dbErr != nil && dbErr != store.ErrUpstreamNotConfigured {
		return EffectiveUpstream{}, dbErr
	}
	return EffectiveUpstream{Source: "none"}, nil
}

// Endpoints 返回两个协议当前生效的端点集合（仅含已配置的协议），供动态上游客户端使用。
func (r *EnvUpstreamResolver) Endpoints(ctx context.Context) (map[domain.Protocol]upstream.Endpoint, error) {
	out := make(map[domain.Protocol]upstream.Endpoint)
	for _, p := range []domain.Protocol{domain.ProtocolSystemOne, domain.ProtocolDecisions} {
		eff, err := r.Resolve(ctx, p)
		if err != nil {
			return nil, err
		}
		// 无地址或无凭证都视为该协议未配置：凭证缺失的端点若进入端点集，
		// 会使动态客户端构造失败并保留旧 client，导致已清除的旧凭证继续生效。
		if eff.Source == "none" || eff.Endpoint.URL == "" || eff.Endpoint.APIKey.IsEmpty() {
			continue
		}
		out[p] = eff.Endpoint
	}
	return out, nil
}
