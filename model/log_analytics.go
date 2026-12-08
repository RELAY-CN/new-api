package model

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

// LogAnalyticsQuery 的 UserID 和 Groups 由服务端权限判断填充；nil Groups 表示不限分组。
type LogAnalyticsQuery struct {
	Start, End int64
	UserID     int
	Groups     []string
	ByChannel  bool
}

// LogAnalyticsRow 只含聚合量；渠道标识在控制器按用户权限转换后才返回。
type LogAnalyticsRow struct {
	ChannelID    int     `json:"-"`
	ChannelName  string  `json:"channel_name,omitempty"`
	Channel      *int    `json:"channel_id,omitempty"`
	Alias        int     `json:"channel_alias,omitempty"`
	Group        string  `json:"group,omitempty"`
	Requests     int64   `json:"requests"`
	Successful   int64   `json:"successful"`
	Failed       int64   `json:"failed"`
	SuccessRate  float64 `json:"success_rate"`
	InputTokens  int64   `json:"input_tokens"`
	CachedTokens int64   `json:"cached_tokens"`
	CacheRate    float64 `json:"cache_rate"`
}

type LogAnalytics struct {
	Total LogAnalyticsRow   `json:"total"`
	Rows  []LogAnalyticsRow `json:"rows"`
}

type logAnalyticsRequest struct {
	success       bool
	input, cached int64
}

// QueryLogAnalytics 按请求去重日志；同一请求的消费记录优先于重试错误。
// 不使用 SQL JSON 函数，也不跨主库和日志库 JOIN，兼容分离的日志数据库。
func QueryLogAnalytics(ctx context.Context, query LogAnalyticsQuery) (LogAnalytics, error) {
	result := LogAnalytics{Rows: make([]LogAnalyticsRow, 0)}
	tx := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select("id, user_id, request_id, type, channel_id, "+logGroupCol+", prompt_tokens, other").
		Where("created_at >= ? AND created_at <= ? AND type IN ?", query.Start, query.End, []int{LogTypeConsume, LogTypeError})
	if query.UserID > 0 {
		tx = tx.Where("user_id = ?", query.UserID)
	}
	if query.Groups != nil {
		if len(query.Groups) == 0 {
			return result, nil
		}
		tx = tx.Where(logGroupCol+" IN ?", query.Groups)
	}
	const maxAnalyticsRows = 200000
	rows, err := tx.Limit(maxAnalyticsRows + 1).Rows()
	if err != nil {
		return result, err
	}
	defer rows.Close()
	total := make(map[string]logAnalyticsRequest)
	groups := make(map[string]map[string]logAnalyticsRequest)
	dimensions := make(map[string]LogAnalyticsRow)
	count := 0
	for rows.Next() {
		count++
		if count > maxAnalyticsRows {
			return result, common.NewMessage("Too many records. Select a shorter time range.")
		}
		var log Log
		if err := LOG_DB.ScanRows(rows, &log); err != nil {
			return result, err
		}
		requestID := fmt.Sprintf("%d:%s", log.UserId, log.RequestId)
		if log.RequestId == "" {
			requestID = fmt.Sprintf("legacy:%d:%d", log.Id, count)
		}
		key := log.Group
		if query.ByChannel {
			key = strconv.Itoa(log.ChannelId)
		}
		if groups[key] == nil {
			groups[key] = make(map[string]logAnalyticsRequest)
			dimension := LogAnalyticsRow{}
			if query.ByChannel {
				dimension.ChannelID = log.ChannelId
			} else {
				dimension.Group = log.Group
			}
			dimensions[key] = dimension
		}
		value := logAnalyticsRequest{success: log.Type == LogTypeConsume}
		if value.success {
			other := gjson.Parse(log.Other)
			value.cached = max(other.Get("cache_tokens").Int(), 0)
			value.input = max(int64(log.PromptTokens), 0)
			if explicit := other.Get("input_tokens_total"); explicit.Exists() && explicit.Int() > 0 {
				value.input = explicit.Int()
			} else if other.Get("usage_semantic").String() == "anthropic" {
				write := other.Get("cache_write_tokens")
				writeTokens := write.Int()
				if !write.Exists() {
					writeTokens = max(other.Get("cache_creation_tokens").Int(),
						other.Get("cache_creation_tokens_5m").Int()+other.Get("cache_creation_tokens_1h").Int()+other.Get("cache_creation_tokens_12h").Int())
				}
				value.input += value.cached + max(writeTokens, 0)
			}
			value.cached = min(value.cached, value.input)
		}
		if prior, exists := total[requestID]; !exists || !prior.success && value.success {
			total[requestID] = value
		}
		if prior, exists := groups[key][requestID]; !exists || !prior.success && value.success {
			groups[key][requestID] = value
		}
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	result.Total.addRequests(total)
	for key, requests := range groups {
		row := dimensions[key]
		row.addRequests(requests)
		result.Rows = append(result.Rows, row)
	}
	sort.Slice(result.Rows, func(i, j int) bool {
		if query.ByChannel {
			return result.Rows[i].ChannelID < result.Rows[j].ChannelID
		}
		return result.Rows[i].Group < result.Rows[j].Group
	})
	return result, nil
}

func (row *LogAnalyticsRow) addRequests(requests map[string]logAnalyticsRequest) {
	row.Requests = int64(len(requests))
	for _, request := range requests {
		if request.success {
			row.Successful++
		}
		row.InputTokens += request.input
		row.CachedTokens += request.cached
	}
	row.Failed = row.Requests - row.Successful
	if row.Requests > 0 {
		row.SuccessRate = float64(row.Successful) / float64(row.Requests) * 100
	}
	if row.InputTokens > 0 {
		row.CacheRate = float64(row.CachedTokens) / float64(row.InputTokens) * 100
	}
}
