package adminapi

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/store"
)

// handleConfigStatus 返回配置的提交版本、当前实例生效版本与加载告警（ADR-0009）。
func (a *API) handleConfigStatus(c *gin.Context) {
	out := gin.H{}
	if a.status != nil {
		version, builtAt, ready, warnings := a.status.SnapshotStatus(c.Request.Context())
		out["snapshot"] = gin.H{
			"version":  version,
			"built_at": builtAt,
			"ready":    ready,
			"warnings": warnings,
		}
	} else {
		out["snapshot"] = gin.H{"ready": false, "warnings": []string{"状态来源未配置"}}
	}
	// 库中提交版本（可能领先于本实例生效版本）。
	if a.config != nil {
		if st, err := a.config.Load(c.Request.Context()); err == nil {
			out["committed_version"] = st.Version
			out["counts"] = gin.H{
				"rules":      len(st.Config.Rules),
				"categories": len(st.Config.Categories),
				"profiles":   len(st.Config.Profiles),
			}
		}
	}
	c.JSON(http.StatusOK, out)
}

// maxImportBytes 是导入请求体上限（与 CLI 一致）。
const maxImportBytes = 16 << 20

// handleConfigImport 导入配置。body 即 CLI 的 JSON 文件内容；
// 查询参数 dry_run=true 时只校验与预览，prune=true 时整体替换文件中出现的节。
func (a *API) handleConfigImport(c *gin.Context) {
	if a.config == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "配置仓储未启用")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxImportBytes))
	if err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "读取请求体失败或文件过大")
		return
	}
	doc, problems := store.ParseConfigFile(data)
	if len(problems) > 0 {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error":    gin.H{"code": "invalid_config_file", "message": "配置文件未通过格式校验"},
			"problems": problems,
		})
		return
	}

	opts := store.ApplyOptions{
		PruneRules:      c.Query("prune") == "true" && doc.HasRules,
		PruneCategories: c.Query("prune") == "true" && doc.HasCategories,
		PruneProfiles:   c.Query("prune") == "true" && doc.HasProfiles,
	}
	dryRun := c.Query("dry_run") == "true"

	// 业务校验（与热更新构建快照同一套），先跑一遍以在 dry-run 与实际提交都给出全部问题。
	if verr := store.ValidateConfig(doc.Set); verr != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error":    gin.H{"code": "invalid_config", "message": verr.Error()},
			"problems": verr.Problems(),
		})
		return
	}

	if dryRun {
		preview, err := a.preview(c, doc, opts)
		if err != nil {
			a.internalError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"dry_run": true, "valid": true, "preview": preview})
		return
	}

	sum, err := a.config.Apply(c.Request.Context(), doc.Set, opts)
	if err != nil {
		var verr *store.ConfigValidationError
		if errors.As(err, &verr) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error":    gin.H{"code": "invalid_config", "message": verr.Error()},
				"problems": verr.Problems(),
			})
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"dry_run": false, "version": sum.Version, "summary": gin.H{
		"rules":      gin.H{"changed": sum.Rules.Changed, "deleted": sum.Rules.Deleted},
		"categories": gin.H{"changed": sum.Categories.Changed, "deleted": sum.Categories.Deleted},
		"profiles":   gin.H{"changed": sum.Profiles.Changed, "deleted": sum.Profiles.Deleted},
	}})
}

// preview 对比库中现状与输入，给出增删改的预览计数（不写库）。
func (a *API) preview(c *gin.Context, doc store.ConfigDoc, opts store.ApplyOptions) (gin.H, error) {
	cur, err := a.config.Load(c.Request.Context())
	if err != nil {
		return nil, err
	}
	diff := func(existingKeys map[string]bool, inputKeys []string, prune bool) gin.H {
		inputSet := map[string]bool{}
		for _, k := range inputKeys {
			inputSet[k] = true
		}
		var added, updated, deleted int
		for _, k := range inputKeys {
			if existingKeys[k] {
				updated++ // 无法在此判断内容是否变化，按"可能被更新"计；实际提交不重复写入未变项。
			} else {
				added++
			}
		}
		if prune {
			for k := range existingKeys {
				if !inputSet[k] {
					deleted++
				}
			}
		}
		return gin.H{"added": added, "updated_or_same": updated, "deleted": deleted}
	}

	ruleKeys := map[string]bool{}
	for _, r := range cur.Config.Rules {
		ruleKeys[r.ID] = true
	}
	var inRules []string
	for _, r := range doc.Set.Rules {
		inRules = append(inRules, r.ID)
	}

	catKeys := map[string]bool{}
	for _, cat := range cur.Config.Categories {
		catKeys[cat.Code] = true
	}
	var inCats []string
	for _, cat := range doc.Set.Categories {
		inCats = append(inCats, cat.Code)
	}

	profKeys := map[string]bool{}
	profKeyStr := func(protocol, qid, kind string) string { return protocol + "/" + qid + "/" + kind }
	for _, p := range cur.Config.Profiles {
		profKeys[profKeyStr(string(p.Protocol), p.QuestionID, string(p.Kind))] = true
	}
	var inProfs []string
	for _, p := range doc.Set.Profiles {
		inProfs = append(inProfs, profKeyStr(string(p.Protocol), p.QuestionID, string(p.Kind)))
	}

	out := gin.H{}
	if doc.HasRules {
		out["rules"] = diff(ruleKeys, inRules, opts.PruneRules)
	}
	if doc.HasCategories {
		out["categories"] = diff(catKeys, inCats, opts.PruneCategories)
	}
	if doc.HasProfiles {
		out["profiles"] = diff(profKeys, inProfs, opts.PruneProfiles)
	}
	return out, nil
}

// handleConfigExport 导出当前配置（与 CLI export 相同的 JSON），作为附件下载。
func (a *API) handleConfigExport(c *gin.Context) {
	if a.config == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "配置仓储未启用")
		return
	}
	st, err := a.config.Export(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	data, err := store.MarshalConfigFile(st.Config)
	if err != nil {
		a.internalError(c, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="delens-config.json"`)
	c.Data(http.StatusOK, "application/json; charset=utf-8", data)
}
