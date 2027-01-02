package controller

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"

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
	if requestedGroup != "" {
		allowedGroups = []string{requestedGroup}
	}
	// 单次任务只覆盖部分模型与分组。按完成时间逐组取最新成功值，兼容旧任务中的批量结果。
	modelJSON, err := common.Marshal(modelName)
	if err != nil {
		return nil, err
	}
	pattern := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(string(modelJSON))
	rows, err := model.DB.Model(&model.SystemTask{}).Select("updated_at", "result").
		Where("type IN ? AND status = ?", []string{model.SystemTaskTypeFingerprintTest, model.SystemTaskTypeManualFingerprint}, model.SystemTaskStatusSucceeded).
		Where("result LIKE ? ESCAPE '!'", "%"+pattern+"%").Order("updated_at DESC, id DESC").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	visible := make(map[string]bool, len(allowedGroups))
	for _, group := range allowedGroups {
		visible[group] = true
	}
	var metrics fingerprintMetricsData
	for len(visible) > 0 && rows.Next() {
		var updatedAt int64
		var raw string
		if err := rows.Scan(&updatedAt, &raw); err != nil {
			return nil, err
		}
		var result fingerprintTaskResult
		if err := common.UnmarshalJsonStr(raw, &result); err != nil {
			return nil, err
		}
		for _, entry := range result.Entries {
			if entry.Model != modelName || !visible[entry.Group] || entry.Candidate == "" || entry.Probability == nil || *entry.Probability < 0 || *entry.Probability > 1 {
				continue
			}
			delete(visible, entry.Group)
			metrics.UpdatedAt = max(metrics.UpdatedAt, updatedAt)
			metrics.Groups = append(metrics.Groups, entry)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(metrics.Groups) == 0 {
		return nil, nil
	}
	slices.SortFunc(metrics.Groups, func(a, b fingerprintTaskEntry) int { return cmp.Compare(a.Group, b.Group) })
	return &metrics, nil
}
