package adminapi

import (
	"context"
	"errors"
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
		TraceID:    c.Query("trace_id"),
		Protocol:   c.Query("protocol"),
		RouteState: c.Query("route_state"),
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

func effectiveLimit(n int) int {
	if n <= 0 {
		return 50
	}
	if n > 200 {
		return 200
	}
	return n
}
