package token

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/common/helper"
	"github.com/yeying-community/router/common/network"
	"github.com/yeying-community/router/common/random"
	"github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/admin/presenter"
	tokensvc "github.com/yeying-community/router/internal/admin/service/token"
	"gorm.io/gorm"
)

const tokenNotFoundMessage = "令牌不存在或无权访问"
const tokenNotFoundCode = "token_not_found"

// maxPageSize 是所有列表接口 page_size 的硬上限。
const maxPageSize = 100

// resolvePageSize 解析 page_size：缺省用 config.ItemsPerPage,>100 夹到 100,<1 回退缺省。
func resolvePageSize(c *gin.Context) int {
	pageSize, err := strconv.Atoi(c.Query("page_size"))
	if err != nil || pageSize < 1 {
		return config.ItemsPerPage
	}
	if pageSize > maxPageSize {
		return maxPageSize
	}
	return pageSize
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetString(ctxkey.Id)
	page, _ := strconv.Atoi(c.Query("page"))
	if page < 1 {
		page = 1
	}
	pageSize := resolvePageSize(c)
	statusFilter, _ := strconv.Atoi(c.Query("status"))

	orderBy := c.Query("order_by")
	order := c.Query("order")
	tokens, err := tokensvc.GetAllFiltered(userId, (page-1)*pageSize, pageSize, orderBy, order, statusFilter)

	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	total, err := tokensvc.CountFiltered(userId, statusFilter)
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
		"data":    presenter.NewTokens(tokens),
		"meta": gin.H{
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		},
	})
	return
}

func SearchTokens(c *gin.Context) {
	userId := c.GetString(ctxkey.Id)
	keyword := c.Query("keyword")
	tokens, err := tokensvc.Search(userId, keyword)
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
		"data":    presenter.NewTokens(tokens),
	})
	return
}

func SearchAdminTokens(c *gin.Context) {
	keyword := strings.TrimSpace(c.Query("keyword"))
	query := model.DB.Model(&model.Token{}).Order("updated_time desc")
	if keyword != "" {
		likeKeyword := "%" + keyword + "%"
		query = query.Where("name LIKE ? OR id LIKE ?", likeKeyword, likeKeyword)
	}
	rows := make([]*model.Token, 0)
	if err := query.Limit(50).Find(&rows).Error; err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    presenter.NewTokens(rows),
	})
}

func GetToken(c *gin.Context) {
	id := c.Param("id")
	userId := c.GetString(ctxkey.Id)
	if id == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "id 为空",
		})
		return
	}
	token, err := tokensvc.GetByIDs(id, userId)
	if err != nil {
		message := err.Error()
		code := ""
		if errors.Is(err, gorm.ErrRecordNotFound) {
			message = tokenNotFoundMessage
			code = tokenNotFoundCode
		}
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": message,
			"code":    code,
		})
		return
	}
	token.GroupRouteOrder, err = model.ListTokenGroupRouteOrder(token.Id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    presenter.NewToken(token),
	})
	return
}

var listTokenUserEntitlementSourcesFn = model.ListUserEntitlementSources

func validateTokenGroupRouteOrder(userID string, groupIDs []string, currentOrder []string) error {
	sources, err := listTokenUserEntitlementSourcesFn(strings.TrimSpace(userID))
	if err != nil {
		return err
	}
	allowed := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		groupID := strings.TrimSpace(source.GroupID)
		if groupID != "" {
			allowed[groupID] = struct{}{}
		}
	}
	for i := range groupIDs {
		groupIDs[i] = strings.TrimSpace(groupIDs[i])
	}
	if slices.Contains(groupIDs, model.PersonalDefaultGroupID) {
		if !slices.Contains(currentOrder, model.PersonalDefaultGroupID) {
			enabled, err := model.PersonalDefaultGroupEnabled(userID)
			if err != nil {
				return err
			}
			if !enabled {
				return fmt.Errorf("请先启用个人默认分组")
			}
		}
		allowed[model.PersonalDefaultGroupID] = struct{}{}
	}
	seen := make(map[string]struct{}, len(groupIDs))
	for _, groupID := range groupIDs {
		normalized := strings.TrimSpace(groupID)
		if normalized == "" {
			return fmt.Errorf("分组顺序中包含空分组")
		}
		if _, ok := allowed[normalized]; !ok {
			return fmt.Errorf("分组不在当前用户的有效权益中")
		}
		if _, ok := seen[normalized]; ok {
			return fmt.Errorf("分组顺序中不能包含重复分组")
		}
		seen[normalized] = struct{}{}
	}
	if len(seen) != len(allowed) {
		return fmt.Errorf("请包含当前所有有权益的分组")
	}
	return nil
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetString(ctxkey.TokenId)
	userId := c.GetString(ctxkey.Id)
	if tokenId == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "当前访问凭证未绑定具体令牌",
		})
		return
	}
	token, err := tokensvc.GetByIDs(tokenId, userId)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	totalGranted := token.RemainQuota + token.UsedQuota
	totalAvailable := token.RemainQuota
	if token.UnlimitedQuota {
		totalGranted = 0
		totalAvailable = 0
	}
	totalRequestGranted := token.RemainRequestCount + token.UsedRequestCount
	totalRequestAvailable := token.RemainRequestCount
	if token.UnlimitedRequestCount {
		totalRequestGranted = 0
		totalRequestAvailable = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"object":                        "token_credit_summary",
			"token_id":                      strings.TrimSpace(token.Id),
			"token_name":                    token.Name,
			"status":                        token.Status,
			"unlimited_quota":               token.UnlimitedQuota,
			"total_granted":                 totalGranted,
			"total_used":                    token.UsedQuota,
			"total_available":               totalAvailable,
			"remaining_amount":              token.RemainQuota,
			"used_amount":                   token.UsedQuota,
			"unlimited_request_count":       token.UnlimitedRequestCount,
			"total_request_count_granted":   totalRequestGranted,
			"total_request_count_used":      token.UsedRequestCount,
			"total_request_count_available": totalRequestAvailable,
			"remaining_request_count":       token.RemainRequestCount,
			"used_request_count":            token.UsedRequestCount,
			"created_at":                    token.CreatedTime * 1000,
			"updated_at":                    token.UpdatedTime * 1000,
			"accessed_at":                   token.AccessedTime * 1000,
			"expires_at":                    expiredAt * 1000,
		},
	})
}

func normalizeTokenRequestCountLimit(token *model.Token) {
	if token == nil {
		return
	}
	if token.RemainRequestCount == 0 && !token.UnlimitedRequestCount {
		token.UnlimitedRequestCount = true
	}
}

func validateToken(c *gin.Context, token model.Token) error {
	if len(token.Name) > 30 {
		return fmt.Errorf("令牌名称过长")
	}
	if token.RemainRequestCount < 0 {
		return fmt.Errorf("请求次数不能为负数")
	}
	if token.RPMLimit != nil && *token.RPMLimit < 0 {
		return fmt.Errorf("Token RPM 不能为负数")
	}
	if token.ConcurrencyLimit != nil && *token.ConcurrencyLimit < 0 {
		return fmt.Errorf("Token 并发上限不能为负数")
	}
	if token.OutputTPSLimit != nil && *token.OutputTPSLimit < 0 {
		return fmt.Errorf("Token 输出 TPS 不能为负数")
	}
	if policy := strings.TrimSpace(token.RoutePolicy); policy != "" && policy != model.RoutePolicyGroupOrder && !model.IsPersonalRoutePolicy(policy) {
		return fmt.Errorf("路由策略无效")
	}
	if token.Subnet != nil && *token.Subnet != "" {
		err := network.IsValidSubnets(*token.Subnet)
		if err != nil {
			return fmt.Errorf("无效的网段：%s", err.Error())
		}
	}
	return nil
}

func sameTokenModels(left, right *string) bool {
	var a, b string
	if left != nil {
		a = strings.TrimSpace(*left)
	}
	if right != nil {
		b = strings.TrimSpace(*right)
	}
	return a == b
}

func validateTokenOrderPolicy(policy string, order []string) error {
	if model.NormalizePersonalRoutePolicy(policy) != model.RoutePolicyGroupOrder && slices.Contains(order, model.PersonalDefaultGroupID) {
		return fmt.Errorf("个人默认分组需要使用分组顺序策略")
	}
	return nil
}

var buildUserEntitlementModelsFn = model.BuildUserEntitlementModels

func validateTokenModelEntitlement(ctx context.Context, userID string, token model.Token) error {
	normalizedUserID := strings.TrimSpace(userID)
	if normalizedUserID == "" {
		return fmt.Errorf("用户 ID 为空")
	}
	payload, err := buildUserEntitlementModelsFn(ctx, normalizedUserID)
	if err != nil {
		return err
	}
	availableModels := make(map[string]struct{}, len(payload.Models))
	for _, modelName := range payload.Models {
		normalizedModel := strings.TrimSpace(modelName)
		if normalizedModel == "" {
			continue
		}
		availableModels[normalizedModel] = struct{}{}
	}
	if model.TokenAllowsPersonalGroup(token.RoutePolicy, token.GroupRouteOrder) {
		personalModels, err := model.ListPersonalChannelModels(normalizedUserID)
		if err != nil {
			return err
		}
		for _, modelName := range personalModels {
			availableModels[modelName] = struct{}{}
		}
	}

	if len(availableModels) == 0 {
		return fmt.Errorf("当前路由范围暂无可用模型，请选择有可用渠道的个人分组或获取平台权益")
	}
	if token.Models == nil || strings.TrimSpace(*token.Models) == "" {
		return nil
	}
	requestedModels := model.NormalizeChannelModelIDsPreserveOrder(strings.Split(*token.Models, ","))
	if len(requestedModels) == 0 {
		return fmt.Errorf("当前路由范围暂无可用模型，请选择有可用渠道的个人分组或获取平台权益")
	}
	missingModels := make([]string, 0)
	for _, modelName := range requestedModels {
		if _, ok := availableModels[modelName]; !ok {
			missingModels = append(missingModels, modelName)
		}
	}
	if len(missingModels) > 0 {
		return fmt.Errorf("模型范围包含当前账号不可用模型：%s", strings.Join(missingModels, ", "))
	}
	return nil
}

func AddToken(c *gin.Context) {
	token := model.Token{}
	err := c.ShouldBindJSON(&token)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if token.RoutePolicy == "" {
		token.RoutePolicy = model.RoutePolicyGroupOrder
	}
	normalizeTokenRequestCountLimit(&token)
	err = validateToken(c, token)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("参数错误：%s", err.Error()),
		})
		return
	}
	userID := c.GetString(ctxkey.Id)
	if token.GroupRouteOrder != nil {
		if err := validateTokenGroupRouteOrder(userID, token.GroupRouteOrder, nil); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": fmt.Sprintf("分组顺序无效：%s", err.Error())})
			return
		}
	}
	if err = validateTokenOrderPolicy(token.RoutePolicy, token.GroupRouteOrder); err == nil {
		err = validateTokenModelEntitlement(c.Request.Context(), userID, token)
	}
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	now := helper.GetTimestamp()
	cleanToken := model.Token{
		UserId:                userID,
		Name:                  token.Name,
		Key:                   random.GenerateKey(),
		CreatedTime:           now,
		UpdatedTime:           now,
		AccessedTime:          now,
		ExpiredTime:           token.ExpiredTime,
		RemainQuota:           token.RemainQuota,
		UnlimitedQuota:        token.UnlimitedQuota,
		RemainRequestCount:    token.RemainRequestCount,
		UnlimitedRequestCount: token.UnlimitedRequestCount,
		RPMLimit:              tokenAdmissionLimitOrZero(token.RPMLimit),
		ConcurrencyLimit:      tokenAdmissionLimitOrZero(token.ConcurrencyLimit),
		OutputTPSLimit:        tokenAdmissionLimitOrZero(token.OutputTPSLimit),
		Models:                token.Models,
		AutoFailover:          token.AutoFailover,
		RoutePolicy:           model.NormalizePersonalRoutePolicy(token.RoutePolicy),
		Subnet:                token.Subnet,
	}
	if token.GroupRouteOrder != nil {
		err = tokensvc.CreateWithGroupRouteOrder(&cleanToken, token.GroupRouteOrder)
	} else {
		err = tokensvc.Create(&cleanToken)
	}
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if token.GroupRouteOrder != nil {
		cleanToken.GroupRouteOrder = append([]string{}, token.GroupRouteOrder...)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    presenter.NewToken(&cleanToken),
	})
	return
}

func tokenAdmissionLimitOrZero(value *int64) *int64 {
	if value == nil {
		zero := int64(0)
		return &zero
	}
	normalized := *value
	return &normalized
}

func DeleteToken(c *gin.Context) {
	id := c.Param("id")
	userId := c.GetString(ctxkey.Id)
	err := tokensvc.DeleteByID(id, userId)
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
	})
	return
}

func UpdateToken(c *gin.Context) {
	userId := c.GetString(ctxkey.Id)
	statusOnly := c.Query("status_only")
	token := model.Token{}
	err := c.ShouldBindJSON(&token)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	normalizeTokenRequestCountLimit(&token)
	err = validateToken(c, token)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("参数错误：%s", err.Error()),
		})
		return
	}
	cleanToken, err := tokensvc.GetByIDs(token.Id, userId)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if token.RoutePolicy == "" {
		token.RoutePolicy = cleanToken.RoutePolicy
	}
	cleanToken.GroupRouteOrder, err = model.ListTokenGroupRouteOrder(cleanToken.Id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
		return
	}
	if statusOnly == "" && token.GroupRouteOrder != nil {
		if err := validateTokenGroupRouteOrder(userId, token.GroupRouteOrder, cleanToken.GroupRouteOrder); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": fmt.Sprintf("分组顺序无效：%s", err.Error())})
			return
		}
	}
	if token.Status == model.TokenStatusEnabled {
		if cleanToken.Status == model.TokenStatusExpired && cleanToken.ExpiredTime <= helper.GetTimestamp() && cleanToken.ExpiredTime != -1 {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "令牌已过期，无法启用，请先修改令牌过期时间，或者设置为永不过期",
			})
			return
		}
		if cleanToken.Status == model.TokenStatusExhausted && cleanToken.RemainRequestCount <= 0 && !cleanToken.UnlimitedRequestCount {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "令牌请求次数已用尽，无法启用，请先修改令牌剩余请求次数，或者设置为不限次数",
			})
			return
		}
	}
	if statusOnly == "" {
		order := token.GroupRouteOrder
		if order == nil {
			order = cleanToken.GroupRouteOrder
		}
		if err := validateTokenOrderPolicy(token.RoutePolicy, order); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
			return
		}
	}
	// Offline groups keep their saved model scope. Recheck access when the
	// scope changes or the owner explicitly re-enables the token.
	scopeChanged := !sameTokenModels(token.Models, cleanToken.Models) || token.RoutePolicy != cleanToken.RoutePolicy ||
		(token.GroupRouteOrder != nil && !slices.Equal(token.GroupRouteOrder, cleanToken.GroupRouteOrder))
	if (statusOnly == "" && scopeChanged) || (statusOnly != "" && token.Status == model.TokenStatusEnabled) {
		nextToken := *cleanToken
		if statusOnly != "" {
			nextToken.Status = token.Status
		} else {
			nextToken.Models = token.Models
			nextToken.RoutePolicy = token.RoutePolicy
			if token.GroupRouteOrder != nil {
				nextToken.GroupRouteOrder = token.GroupRouteOrder
			}
		}
		err = validateTokenModelEntitlement(c.Request.Context(), userId, nextToken)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	}
	if statusOnly != "" {
		cleanToken.Status = token.Status
	} else {
		// If you add more fields, please also update token.Update()
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.RemainQuota = token.RemainQuota
		cleanToken.UnlimitedQuota = token.UnlimitedQuota
		cleanToken.RemainRequestCount = token.RemainRequestCount
		cleanToken.UnlimitedRequestCount = token.UnlimitedRequestCount
		if token.RPMLimit != nil {
			cleanToken.RPMLimit = tokenAdmissionLimitOrZero(token.RPMLimit)
		}
		if token.ConcurrencyLimit != nil {
			cleanToken.ConcurrencyLimit = tokenAdmissionLimitOrZero(token.ConcurrencyLimit)
		}
		if token.OutputTPSLimit != nil {
			cleanToken.OutputTPSLimit = tokenAdmissionLimitOrZero(token.OutputTPSLimit)
		}
		cleanToken.Models = token.Models
		if token.AutoFailover != nil {
			cleanToken.AutoFailover = token.AutoFailover
		}
		cleanToken.RoutePolicy = model.NormalizePersonalRoutePolicy(token.RoutePolicy)
		cleanToken.Subnet = token.Subnet
		cleanToken.UpdatedTime = helper.GetTimestamp()
	}
	// An older client or a status-only update must not overwrite a concurrent
	// edit of the failover preference with the value read above.
	update := *cleanToken
	update.AutoFailover = nil
	if statusOnly == "" {
		update.AutoFailover = token.AutoFailover
	}
	if statusOnly == "" && token.GroupRouteOrder != nil {
		err = tokensvc.UpdateWithGroupRouteOrder(&update, token.GroupRouteOrder)
	} else {
		err = tokensvc.Update(&update)
	}
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if statusOnly == "" && token.GroupRouteOrder != nil {
		cleanToken.GroupRouteOrder = append([]string{}, token.GroupRouteOrder...)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    presenter.NewToken(cleanToken),
	})
	return
}
