package adminapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/store"
)

// auditStore 是审计查询仓储的最小接口（*store.AuditStore 满足它）。
type auditStore interface {
	Query(ctx context.Context, q store.AuditQuery) ([]store.AuditEvent, bool, error)
	StatsSince(ctx context.Context, since time.Time) (map[string]int, int, error)
}

func (a *API) handleListAuditEvents(c *gin.Context) {
	if a.audit == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "审计查询未启用")
		return
	}
	q := store.AuditQuery{
		TraceID:      c.Query("trace_id"),
		Protocol:     c.Query("protocol"),
		RouteState:   c.Query("route_state"),
		CategoryCode: c.Query("category_code"),
		RuleQuery:    c.Query("rule_query"),
	}
	if v := c.Query("api_key_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			apiError(c, http.StatusBadRequest, "invalid_request", "api_key_id 无效")
			return
		}
		q.APIKeyID = &id
	}
	if v := c.Query("triggered_only"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			apiError(c, http.StatusBadRequest, "invalid_request", "triggered_only 无效")
			return
		}
		q.TriggeredOnly = b
	}
	if v := c.Query("min_probability"); v != "" {
		p, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			apiError(c, http.StatusBadRequest, "invalid_request", "min_probability 必须为 0 到 1 之间的数字")
			return
		}
		q.MinProbability = &p
	}
	if v := c.Query("since"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			apiError(c, http.StatusBadRequest, "invalid_request", "since 必须为 RFC3339 时间格式")
			return
		}
		q.Since = &t
	}
	if v := c.Query("until"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			apiError(c, http.StatusBadRequest, "invalid_request", "until 必须为 RFC3339 时间格式")
			return
		}
		q.Until = &t
	}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			apiError(c, http.StatusBadRequest, "invalid_request", "limit 无效")
			return
		}
		q.Limit = n
	}
	if v := c.Query("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			apiError(c, http.StatusBadRequest, "invalid_request", "offset 无效")
			return
		}
		q.Offset = n
	}

	events, hasMore, err := a.audit.Query(c.Request.Context(), q)
	if err != nil {
		if errors.Is(err, store.ErrInvalidAuditQuery) {
			apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		a.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"audit_events": events, "has_more": hasMore, "offset": q.Offset, "limit": effectiveLimit(q.Limit)})
}

// auditPayloadStore 是可选的触发阈值请求体查询接口（*store.AuditStore 满足它）。
type auditPayloadStore interface {
	GetPayload(ctx context.Context, traceID string) (store.AuditPayload, error)
}

func (a *API) handleGetAuditPayload(c *gin.Context) {
	ps, ok := a.audit.(auditPayloadStore)
	if !ok || ps == nil {
		apiError(c, http.StatusServiceUnavailable, "unavailable", "审计载荷查询未启用")
		return
	}
	traceID := c.Query("trace_id")
	if traceID == "" {
		apiError(c, http.StatusBadRequest, "invalid_request", "缺少 trace_id 参数")
		return
	}
	payload, err := ps.GetPayload(c.Request.Context(), traceID)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidAuditQuery):
			apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
		case errors.Is(err, store.ErrAuditPayloadNotFound):
			apiError(c, http.StatusNotFound, "not_found", err.Error())
		default:
			a.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"payload": payload})
}

func effectiveLimit(n int) int {
	if n <= 0 {
		return 50
	}
	if n > 200 {
		return 200
	}
	return n
}
