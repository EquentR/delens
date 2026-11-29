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
type EnvUpstreamResolver struct {
	store *store.UpstreamStore
	env   map[string]string
	// defaultTimeout 是配置未指定超时（timeout_ms 为 0）时的回退值。
	defaultTimeout time.Duration
}

// NewEnvUpstreamResolver 创建解析器。env 是进程环境变量映射。
func NewEnvUpstreamResolver(s *store.UpstreamStore, env map[string]string, defaultTimeout time.Duration) *EnvUpstreamResolver {
	if defaultTimeout <= 0 {
		defaultTimeout = 10 * time.Second
	}
	return &EnvUpstreamResolver{store: s, env: env, defaultTimeout: defaultTimeout}
}

func envURLKey(p domain.Protocol) string {
	switch p {
	case domain.ProtocolSystemOne:
		return "DELENS_UPSTREAM_SYSTEMONE_URL"
	case domain.ProtocolDecisions:
		return "DELENS_UPSTREAM_DECISIONS_URL"
	}
	return ""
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
	// 配置的 base 地址统一在此拼接协议路径段（B3 语义），下游直接使用完整地址。
	if url := r.env[envURLKey(protocol)]; url != "" {
		cred := upstream.NewSecret(r.env[upstream.CredentialEnv(protocol)])
		return EffectiveUpstream{
			Endpoint: upstream.Endpoint{
				URL:     upstream.EndpointURL(url, protocol),
				APIKey:  cred,
				Timeout: r.defaultTimeout,
			},
			Timeout:      r.defaultTimeout,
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
			Timeout:      timeout,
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
		if eff.Source == "none" || eff.Endpoint.URL == "" {
			continue
		}
		out[p] = eff.Endpoint
	}
	return out, nil
}
