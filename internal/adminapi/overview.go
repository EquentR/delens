package adminapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// handleOverview 汇总运行状态：配置生效状态、上游配置状态、近期审计统计。
// 各子项独立失败时降级为可识别状态，不使整个接口失败（MC-04）。
func (a *API) handleOverview(c *gin.Context) {
	out := gin.H{}

	// 配置生效状态。
	if a.status != nil {
		version, builtAt, ready, warnings := a.status.SnapshotStatus(c.Request.Context())
		out["snapshot"] = gin.H{"version": version, "built_at": builtAt, "ready": ready, "warnings": warnings}
	}

	// 上游配置状态（脱敏，绝不包含凭证）。
	if a.resolver != nil {
		ups := []gin.H{}
		for _, p := range protocols {
			eff, err := a.resolver.Resolve(c.Request.Context(), p)
			if err != nil {
				ups = append(ups, gin.H{"protocol": string(p), "error": "无法读取配置"})
				continue
			}
			ups = append(ups, gin.H{
				"protocol":       string(p),
				"source":         eff.Source,
				"configured":     eff.Source != "none" && eff.Endpoint.URL != "",
				"has_credential": !eff.Endpoint.APIKey.IsEmpty(),
			})
		}
		out["upstreams"] = ups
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
