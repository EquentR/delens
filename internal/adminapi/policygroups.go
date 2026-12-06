package adminapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
)

type policyGroupStore interface {
	List(ctx context.Context) ([]store.PolicyGroup, error)
	Create(ctx context.Context, in store.PolicyGroupInput) (store.PolicyGroup, error)
	Update(ctx context.Context, id int64, in store.PolicyGroupInput) (store.PolicyGroup, error)
	Delete(ctx context.Context, id int64) error
}

type policyGroupReq struct {
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	InjectionMode   string    `json:"injection_mode"`
	CategoryCodes   *[]string `json:"category_codes"`
	BlindSampleRate *float64  `json:"blind_sample_rate"`
}

func (a *API) requirePolicyGroupStore(c *gin.Context) bool {
	if a.policyGroups == nil {
		apiError(c, http.StatusServiceUnavailable, "not_configured", "策略组存储未初始化")
		return false
	}
	return true
}

func parsePolicyGroupReq(c *gin.Context) (store.PolicyGroupInput, bool) {
	var req policyGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return store.PolicyGroupInput{}, false
	}
	in, err := store.NormalizePolicyGroupInput(store.PolicyGroupInput{
		Name:            req.Name,
		Description:     req.Description,
		InjectionMode:   domain.InjectionMode(req.InjectionMode),
		CategoryCodes:   req.CategoryCodes,
		BlindSampleRate: req.BlindSampleRate,
	})
	if err != nil {
		apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return store.PolicyGroupInput{}, false
	}
	return in, true
}

func (a *API) writePolicyGroupErr(c *gin.Context, err error) {
	var unknownCats *store.ErrPolicyGroupUnknownCategories
	var inUse *store.ErrPolicyGroupInUse
	switch {
	case errors.Is(err, store.ErrInvalidPolicyGroup):
		apiError(c, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.As(err, &unknownCats):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error": gin.H{
				"code":               "unknown_categories",
				"message":            unknownCats.Error(),
				"missing_categories": unknownCats.Missing,
			},
		})
	case errors.Is(err, store.ErrPolicyGroupNameExists):
		apiError(c, http.StatusConflict, "name_conflict", "策略组名称已存在")
	case errors.As(err, &inUse):
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{
			"error": gin.H{
				"code":    "in_use",
				"message": inUse.Error(),
				"keys":    inUse.KeyNames,
			},
		})
	case errors.Is(err, store.ErrPolicyGroupNotFound):
		apiError(c, http.StatusNotFound, "not_found", "策略组不存在")
	default:
		a.internalError(c, err)
	}
}

func (a *API) handleListPolicyGroups(c *gin.Context) {
	if !a.requirePolicyGroupStore(c) {
		return
	}
	list, err := a.policyGroups.List(c.Request.Context())
	if err != nil {
		a.internalError(c, err)
		return
	}
	if list == nil {
		list = []store.PolicyGroup{}
	}
	c.JSON(http.StatusOK, gin.H{"policy_groups": list})
}

func (a *API) handleCreatePolicyGroup(c *gin.Context) {
	if !a.requirePolicyGroupStore(c) {
		return
	}
	in, ok := parsePolicyGroupReq(c)
	if !ok {
		return
	}
	pg, err := a.policyGroups.Create(c.Request.Context(), in)
	if err != nil {
		a.writePolicyGroupErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"policy_group": pg})
}

func (a *API) handleUpdatePolicyGroup(c *gin.Context) {
	if !a.requirePolicyGroupStore(c) {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	in, ok := parsePolicyGroupReq(c)
	if !ok {
		return
	}
	pg, err := a.policyGroups.Update(c.Request.Context(), id, in)
	if err != nil {
		a.writePolicyGroupErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"policy_group": pg})
}

func (a *API) handleDeletePolicyGroup(c *gin.Context) {
	if !a.requirePolicyGroupStore(c) {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	if err := a.policyGroups.Delete(c.Request.Context(), id); err != nil {
		a.writePolicyGroupErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
