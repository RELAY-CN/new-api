package service

import (
	"context"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

type TokenPriceSummary struct {
	Total   float64            `json:"total_usd"`
	Amounts map[string]float64 `json:"amounts_usd,omitempty"`
	Skipped int                `json:"skipped"`
}

type logTokenDetails struct {
	Admin struct {
		BillingModel string `json:"billing_model"`
	} `json:"admin_info"`
	Semantic    string `json:"usage_semantic"`
	Claude      bool   `json:"claude"`
	Cache       int    `json:"cache_tokens"`
	Creation    int    `json:"cache_creation_tokens"`
	Write       int    `json:"cache_write_tokens"`
	Write5m     int    `json:"cache_creation_tokens_5m"`
	Write1h     int    `json:"cache_creation_tokens_1h"`
	Write12h    int    `json:"cache_creation_tokens_12h"`
	Image       int    `json:"image_output"`
	ImageCache  *int   `json:"image_cache_tokens"`
	AudioIn     int    `json:"audio_input"`
	AudioOut    int    `json:"audio_output"`
	AudioTokens int    `json:"audio_input_token_count"`
	Tokens      struct {
		ImageOutput int `json:"img_o"`
		AudioIn     int `json:"ai"`
		AudioOut    int `json:"ao"`
	} `json:"billing_tokens"`
}

type tokenPrice struct {
	expression string
	hash       string
	vars       map[string]bool
}

func (price tokenPrice) cost(prompt, completion int, d logTokenDetails) (float64, bool) {
	if price.expression == "" || prompt < 0 || completion < 0 {
		return 0, false
	}
	if d.Semantic == "" && d.Claude {
		d.Semantic = "anthropic"
	}
	// 旧日志的 image_output 保存的是输入图像 token，真正的图像输出在 billing_tokens.img_o。
	usage := dto.Usage{
		PromptTokens: prompt, CompletionTokens: completion, UsageSemantic: d.Semantic,
		ClaudeCacheCreation5mTokens: d.Write5m, ClaudeCacheCreation1hTokens: d.Write1h,
	}
	input := &usage.PromptTokensDetails
	input.CachedTokens = d.Cache
	input.CacheWriteTokens = max(d.Write, d.Creation, d.Write5m+d.Write1h)
	if d.Write12h > 0 {
		input.CacheWriteTokensDetails = &dto.CacheWriteTokenDetails{TTL12hTokens: d.Write12h}
	}
	if d.ImageCache != nil {
		input.CachedTokensDetails = &dto.CachedTokenDetails{ImageTokens: d.ImageCache}
	}
	input.ImageTokens = d.Image
	input.AudioTokens = max(d.AudioIn, d.AudioTokens, d.Tokens.AudioIn)
	usage.CompletionTokenDetails.AudioTokens = max(d.AudioOut, d.Tokens.AudioOut)
	usage.CompletionTokenDetails.ImageTokens = d.Tokens.ImageOutput
	params := BuildTieredTokenParams(&usage, d.Semantic == "anthropic", price.vars)
	rawCost, trace, err := billingexpr.RunExprByHash(price.expression, price.hash, params)
	if err != nil || trace.BillingUnit != billingexpr.BillingUnitToken || rawCost < 0 || math.IsInf(rawCost, 0) || math.IsNaN(rawCost) {
		return 0, false
	}
	return rawCost / 1_000_000, true
}

// TokenListPrice 仅按现价统计消费日志，不读取历史扣费或分组倍率，也不触发结算。
func TokenListPrice(ctx context.Context, start, end int64, group string) (TokenPriceSummary, error) {
	result := TokenPriceSummary{Amounts: make(map[string]float64)}
	lookup, err := model.TokenPriceLookup(ctx)
	if err != nil {
		return result, err
	}
	rows, err := model.LOG_DB.WithContext(ctx).Model(&model.Log{}).
		Select("COALESCE(username, ''), COALESCE(model_name, ''), COALESCE(prompt_tokens, 0), COALESCE(completion_tokens, 0), COALESCE(other, '')").
		Where("type = ? AND created_at BETWEEN ? AND ? AND (prompt_tokens > 0 OR completion_tokens > 0)", model.LogTypeConsume, start, end).Rows()
	if err != nil {
		return result, err
	}
	defer rows.Close()
	prices := make(map[string]tokenPrice)
	for rows.Next() {
		var username, name, other string
		var prompt, completion int
		if err := rows.Scan(&username, &name, &prompt, &completion, &other); err != nil {
			return result, err
		}
		var details logTokenDetails
		if other != "" && common.UnmarshalJsonStr(other, &details) != nil {
			result.Skipped++
			continue
		}
		// 映射请求按实际计价模型重算，榜单仍归入用户请求的模型。
		billingName := details.Admin.BillingModel
		if billingName == "" {
			billingName = name
		}
		price, found := prices[billingName]
		if !found {
			expr := lookup(billingName)
			hash := billingexpr.ExprHashString(expr)
			vars := billingexpr.UsedVarsByHash(expr, hash)
			// 历史日志不保存原始请求、任务用量和时区条件，不能用当前时间或空请求猜价。
			for _, key := range []string{"header", "param", "hour", "minute", "weekday", "month", "day", "u", "image_count", "$env"} {
				if vars[key] {
					expr = ""
					break
				}
			}
			price = tokenPrice{expression: expr, hash: hash, vars: vars}
			prices[billingName] = price
		}
		cost, ok := price.cost(prompt, completion, details)
		if !ok || math.IsInf(result.Total+cost, 0) {
			result.Skipped++
			continue
		}
		result.Total += cost
		switch group {
		case "model":
			result.Amounts[name] += cost
		case "user":
			result.Amounts[username] += cost
		}
	}
	return result, rows.Err()
}
