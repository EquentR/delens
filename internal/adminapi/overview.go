package adminapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/upstream"
)

type protocolOverviewSummary struct {
	Protocol         string `json:"protocol"`
	Configured       bool   `json:"configured"`
	HasCredential    bool   `json:"has_credential"`
	TotalAccounts    int    `json:"total_accounts"`
	EnabledAccounts  int    `json:"enabled_accounts"`
	UsableAccounts   int    `json:"usable_accounts"`
	OpenBreakers     int    `json:"open_breakers"`
	HalfOpenBreakers int    `json:"half_open_breakers"`
}

// handleOverview 汇总运行状态：配置生效状态、上游账号池状态、近期审计统计。
// 各子项独立失败时降级为可识别状态，不使整个接口失败（MC-04）。
func (a *API) handleOverview(c *gin.Context) {
	out := gin.H{}

	// 配置生效状态。
	if a.status != nil {
		version, builtAt, ready, warnings := a.status.SnapshotStatus(c.Request.Context())
		out["snapshot"] = gin.H{"version": version, "built_at": builtAt, "ready": ready, "warnings": warnings}
	}

	// 上游账号池状态（脱敏，绝不包含凭证）。
	if a.upstream != nil {
		list, err := a.upstream.List(c.Request.Context())
		if err != nil {
			ups := make([]gin.H, 0, len(protocols))
			for _, p := range protocols {
				ups = append(ups, gin.H{"protocol": string(p), "error": "无法读取配置"})
			}
			out["upstreams"] = ups
		} else {
			byProto := make(map[domain.Protocol]*protocolOverviewSummary, len(protocols))
			ups := make([]*protocolOverviewSummary, 0, len(protocols))
			for _, p := range protocols {
				s := &protocolOverviewSummary{Protocol: string(p)}
				byProto[p] = s
				ups = append(ups, s)
			}
			for _, acc := range list {
				s, ok := byProto[domain.Protocol(acc.Protocol)]
				if !ok {
					continue
				}
				s.TotalAccounts++
				if acc.Enabled {
					s.EnabledAccounts++
				}
				if acc.HasCredential {
					s.HasCredential = true
				}
				if acc.Enabled && acc.BaseURL != "" && acc.HasCredential {
					s.UsableAccounts++
					s.Configured = true
				}
			}
			for _, st := range a.breakerMap() {
				s, ok := byProto[st.Protocol]
				if !ok {
					continue
				}
				switch st.State {
				case upstream.BreakerOpen:
					s.OpenBreakers++
				case upstream.BreakerHalfOpen:
					s.HalfOpenBreakers++
				}
			}
			out["upstreams"] = ups
		}
	}

	// 近期审计统计（24 小时窗口）。
	if a.audit != nil {
		since := time.Now().Add(-24 * time.Hour)
		if byState, total, err := a.audit.StatsSince(c.Request.Context(), since); err == nil {
			out["audit"] = gin.H{
				"window_hours": 24,
				"total":        total,
				"by_state":     byState,
			}
		} else {
			out["audit"] = gin.H{"error": "无法统计审计事件"}
		}
	}

	out["generated_at"] = time.Now().UTC()
	c.JSON(http.StatusOK, out)
}
