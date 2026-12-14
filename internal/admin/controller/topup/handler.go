package topup

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/internal/admin/model"
)

type upsertTopupPlanRequest struct {
	Id                       string   `json:"id"`
	Name                     string   `json:"name"`
	GroupID                  string   `json:"group_id"`
	Amount                   float64  `json:"amount"`
	AmountCurrency           string   `json:"amount_currency"`
	QuotaAmount              float64  `json:"quota_amount"`
	QuotaCurrency            string   `json:"quota_currency"`
	ValidityDays             int      `json:"validity_days"`
	MaxConcurrencyPerUser    int      `json:"max_concurrency_per_user"`
	MaxConcurrencyPerPackage int      `json:"max_concurrency_per_package"`
	VisibilityScope          string   `json:"visibility_scope"`
	VisibleUserIDs           []string `json:"visible_user_ids"`
	Enabled                  bool     `json:"enabled"`
	PublicVisible            *bool    `json:"public_visible"`
	SortOrder                int      `json:"sort_order"`
}

func GetAdminTopupPlans(c *gin.Context) {
	items, err := model.ListTopupPlans()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    items,
	})
}

func CreateAdminTopupPlan(c *gin.Context) {
	request := upsertTopupPlanRequest{}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	publicVisible := true
	if request.PublicVisible != nil {
		publicVisible = *request.PublicVisible
	}
	visibilityScope := strings.TrimSpace(request.VisibilityScope)
	if visibilityScope == "" {
		if publicVisible {
			visibilityScope = model.ServicePackageVisibilityScopeAll
		} else {
			visibilityScope = model.ServicePackageVisibilityScopeUser
		}
	}
	row, err := model.CreateTopupPlan(model.TopupPlan{
		Name:                     request.Name,
		GroupID:                  request.GroupID,
		Amount:                   request.Amount,
		AmountCurrency:           request.AmountCurrency,
		QuotaAmount:              request.QuotaAmount,
		QuotaCurrency:            request.QuotaCurrency,
		ValidityDays:             request.ValidityDays,
		MaxConcurrencyPerUser:    request.MaxConcurrencyPerUser,
		MaxConcurrencyPerPackage: request.MaxConcurrencyPerPackage,
		VisibilityScope:          visibilityScope,
		VisibleUserIDs:           request.VisibleUserIDs,
		Enabled:                  request.Enabled,
		PublicVisible:            publicVisible,
		SortOrder:                request.SortOrder,
	})
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    row,
	})
}

func UpdateAdminTopupPlan(c *gin.Context) {
	request := upsertTopupPlanRequest{}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	publicVisible := true
	if request.PublicVisible != nil {
		publicVisible = *request.PublicVisible
	} else {
		existing, err := model.GetTopupPlanByID(request.Id)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
		publicVisible = existing.PublicVisible
	}
	visibilityScope := strings.TrimSpace(request.VisibilityScope)
	if visibilityScope == "" {
		if publicVisible {
			visibilityScope = model.ServicePackageVisibilityScopeAll
		} else {
			visibilityScope = model.ServicePackageVisibilityScopeUser
		}
	}
	row, err := model.UpdateTopupPlan(model.TopupPlan{
		Id:                       request.Id,
		Name:                     request.Name,
		GroupID:                  request.GroupID,
		Amount:                   request.Amount,
		AmountCurrency:           request.AmountCurrency,
		QuotaAmount:              request.QuotaAmount,
		QuotaCurrency:            request.QuotaCurrency,
		ValidityDays:             request.ValidityDays,
		MaxConcurrencyPerUser:    request.MaxConcurrencyPerUser,
		MaxConcurrencyPerPackage: request.MaxConcurrencyPerPackage,
		VisibilityScope:          visibilityScope,
		VisibleUserIDs:           request.VisibleUserIDs,
		Enabled:                  request.Enabled,
		PublicVisible:            publicVisible,
		SortOrder:                request.SortOrder,
	})
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    row,
	})
}

func DeleteAdminTopupPlan(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if err := model.DeleteTopupPlan(id); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

type publicTopupPlan struct {
	model.TopupPlan
	CreditAmount int64 `json:"credit_amount,omitempty"`
}

func publicTopupPlans(items []model.TopupPlan) []publicTopupPlan {
	plans := make([]publicTopupPlan, len(items))
	for i, item := range items {
		plans[i].TopupPlan = item
		// A missing rate makes only this plan unavailable.
		if credit, err := item.CreditAmountYYC(); err == nil {
			plans[i].CreditAmount = credit
		}
	}
	return plans
}

func GetPublicTopupPlans(c *gin.Context) {
	items, err := model.ListPublicTopupPlansForUser(strings.TrimSpace(c.GetString(ctxkey.Id)))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    publicTopupPlans(items),
	})
}
