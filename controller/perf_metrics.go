package controller

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

func usablePerfMetricGroups(c *gin.Context) []string {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroups := service.GetUserUsableGroups(userGroup)
	// A non-nil empty list restricts the metrics query to zero groups.
	groups := make([]string, 0, len(usableGroups))
	for group := range usableGroups {
		if group == "auto" || ratio_setting.ContainsGroupRatio(group) {
			groups = append(groups, group)
		}
	}
	return groups
}

func GetPerfMetricsSummary(c *gin.Context) {
	getPerfMetricsSummary(c, usablePerfMetricGroups(c))
}

func GetDashboardPerfMetricsSummary(c *gin.Context) {
	getPerfMetricsSummary(c, append(lo.Keys(ratio_setting.GetGroupRatioCopy()), "auto"))
}

func getPerfMetricsSummary(c *gin.Context, groups []string) {
	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}

	recentModels := c.QueryArray("recent_model")
	if len(recentModels) > perfmetrics.MaxRecentModels {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	result, err := perfmetrics.QuerySummaryAll(hours, groups, recentModels...)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}

func GetPerfMetrics(c *gin.Context) {
	modelName := c.Query("model")
	if modelName == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "model is required",
		})
		return
	}

	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}

	allowedGroups := usablePerfMetricGroups(c)
	result, err := perfmetrics.Query(perfmetrics.QueryParams{
		Model:         modelName,
		Group:         c.Query("group"),
		Hours:         hours,
		AllowedGroups: allowedGroups,
	})
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}
	fingerprint, err := getFingerprintMetricsForModel(modelName, allowedGroups, c.Query("group"))
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": modelPerfMetricsResponse{
			QueryResult: result,
			Fingerprint: fingerprint,
		},
	})
}

type fingerprintMetricsData struct {
	UpdatedAt int64                  `json:"updated_at"`
	Groups    []fingerprintTaskEntry `json:"groups"`
}

type modelPerfMetricsResponse struct {
	perfmetrics.QueryResult
	Fingerprint *fingerprintMetricsData `json:"fingerprint,omitempty"`
}

func getFingerprintMetricsForModel(modelName string, allowedGroups []string, requestedGroup string) (*fingerprintMetricsData, error) {
	if len(allowedGroups) == 0 || (requestedGroup != "" && !slices.Contains(allowedGroups, requestedGroup)) {
		return nil, nil
	}
	// 新一轮可能耗时数分钟，运行中或失败的任务不能覆盖上一次成功的检测。
	task, err := (model.SystemTaskFilter{Type: model.SystemTaskTypeFingerprintTest, Status: model.SystemTaskStatusSucceeded}).Latest()
	if err != nil || task == nil || task.Result == "" {
		return nil, err
	}
	var result fingerprintTaskResult
	if err := common.UnmarshalJsonStr(task.Result, &result); err != nil {
		return nil, err
	}
	entries := slices.DeleteFunc(result.Entries, func(entry fingerprintTaskEntry) bool {
		return entry.Model != modelName || !slices.Contains(allowedGroups, entry.Group) ||
			(requestedGroup != "" && requestedGroup != entry.Group)
	})
	if len(entries) == 0 {
		return nil, nil
	}
	return &fingerprintMetricsData{UpdatedAt: task.UpdatedAt, Groups: entries}, nil
}
