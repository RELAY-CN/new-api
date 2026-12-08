package controller

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetLogAnalytics 返回管理员可见的全局渠道或分组统计。
func GetLogAnalytics(c *gin.Context) { getLogAnalytics(c, true) }

// GetUserLogAnalytics 仅返回本人或服务端核定可用分组的聚合统计。
func GetUserLogAnalytics(c *gin.Context) { getLogAnalytics(c, false) }

func getLogAnalytics(c *gin.Context, admin bool) {
	hours, err := strconv.Atoi(c.DefaultQuery("hours", "24"))
	dimension := c.DefaultQuery("dimension", "group")
	scope := c.DefaultQuery("scope", "self")
	if err != nil || hours < 1 || hours > 168 || dimension != "group" && dimension != "channel" ||
		!admin && scope != "self" && scope != "available_groups" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	end := time.Now().Unix()
	query := model.LogAnalyticsQuery{Start: end - int64(hours)*3600, End: end, ByChannel: dimension == "channel"}
	if !admin {
		id := c.GetInt("id")
		if id <= 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if scope == "self" {
			query.UserID = id
		} else {
			userGroup, err := model.GetUserGroup(id, false)
			if err != nil {
				common.ApiErrorT(c, "Failed to query statistics")
				return
			}
			query.Groups = make([]string, 0)
			for group := range service.GetUserUsableGroups(userGroup) {
				if service.IsUserSelectableGroup(userGroup, group) {
					query.Groups = append(query.Groups, group)
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	result, err := model.QueryLogAnalytics(ctx, query)
	if err != nil {
		common.SysError("query log analytics: " + err.Error())
		common.ApiErrorT(c, "Failed to query statistics")
		return
	}
	if query.ByChannel {
		for i := range result.Rows {
			row := &result.Rows[i]
			if admin {
				row.Channel = common.GetPointer(row.ChannelID)
				if channel, err := model.CacheGetChannel(row.ChannelID); err == nil {
					row.ChannelName = channel.Name
				}
			} else {
				// 编号仅用于本次结果展示，不返回真实渠道身份或任何上游信息。
				row.Alias = i + 1
			}
		}
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, result)
}
