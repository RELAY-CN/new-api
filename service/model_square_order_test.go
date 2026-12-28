package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBuildModelSquareOrder(t *testing.T) {
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.QuotaData{}))
	previousDB := model.DB
	previousOrder := *operation_setting.GetModelSquareSetting()
	previousDataExport := common.DataExportEnabled
	model.DB = database
	t.Cleanup(func() {
		model.DB = previousDB
		*operation_setting.GetModelSquareSetting() = previousOrder
		common.DataExportEnabled = previousDataExport
		modelUsageCache = map[int]modelUsageCacheItem{}
		_ = sqlDB.Close()
	})

	hourAgo := time.Now().Add(-time.Hour).Unix()
	require.NoError(t, database.Create(&[]model.QuotaData{
		{ModelName: "gamma", CreatedAt: hourAgo, Count: 5, TokenUsed: 900},
		// Ties with gamma: byte order puts upper case first.
		{ModelName: "Kappa", CreatedAt: hourAgo, Count: 5, TokenUsed: 900},
		{ModelName: "beta", CreatedAt: hourAgo, Count: 9, TokenUsed: 100},
		{ModelName: "beta", CreatedAt: hourAgo - 3600, Count: 1, TokenUsed: 50},
		// Per-call models can have requests without tokens.
		{ModelName: "delta", CreatedAt: hourAgo, Count: 3},
		{ModelName: "alpha", CreatedAt: hourAgo - 10*24*3600, Count: 99, TokenUsed: 9999},
		{ModelName: "retired", CreatedAt: hourAgo, Count: 50, TokenUsed: 5000},
	}).Error)
	pricing := []model.Pricing{{ModelName: "alpha"}, {ModelName: "beta"}, {ModelName: "delta"}, {ModelName: "gamma"}, {ModelName: "Kappa"}, {ModelName: "zeta"}}
	requests := []string{"beta", "Kappa", "gamma", "delta"}
	tokens := []string{"Kappa", "gamma", "beta"}

	for _, tc := range []struct {
		name       string
		setting    operation_setting.ModelSquareSetting
		dataExport bool
		want       ModelSquareOrder
	}{
		{
			name:       "no config keeps name order",
			setting:    operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{}},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{}, Requests: requests, Tokens: tokens},
		},
		{
			name:       "manual drops unlisted and repeated names",
			setting:    operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{"zeta", "retired", "alpha", "zeta"}},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{"zeta", "alpha"}, Requests: requests, Tokens: tokens},
		},
		{
			name:       "most requests",
			setting:    operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "requests", SortDays: 7},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: requests, Requests: requests, Tokens: tokens},
		},
		{
			name:       "most tokens leaves models without tokens to the name tail",
			setting:    operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "tokens", SortDays: 7},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: tokens, Requests: requests, Tokens: tokens},
		},
		{
			name:       "pinned models come before the most used",
			setting:    operation_setting.ModelSquareSetting{SortMode: "mixed", SortMetric: "tokens", SortDays: 7, SortModels: []string{"delta", "retired", "beta"}},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{"delta", "beta", "Kappa", "gamma"}, Requests: requests, Tokens: tokens},
		},
		{
			name:       "longer period counts older usage",
			setting:    operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "tokens", SortDays: 30},
			dataExport: true,
			want:       ModelSquareOrder{Recommended: []string{"alpha", "Kappa", "gamma", "beta"}, Requests: []string{"alpha", "beta", "Kappa", "gamma", "delta"}, Tokens: []string{"alpha", "Kappa", "gamma", "beta"}},
		},
		{
			name:    "without dashboard data usage sorts fall back to names",
			setting: operation_setting.ModelSquareSetting{SortMode: "mixed", SortMetric: "requests", SortDays: 7, SortModels: []string{"gamma"}},
			want:    ModelSquareOrder{Recommended: []string{"gamma"}, Requests: []string{}, Tokens: []string{}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*operation_setting.GetModelSquareSetting() = tc.setting
			common.DataExportEnabled = tc.dataExport
			modelUsageCache = map[int]modelUsageCacheItem{}

			assert.Equal(t, tc.want, BuildModelSquareOrder(pricing))
		})
	}

	// The public model square gets names only, never usage figures.
	*operation_setting.GetModelSquareSetting() = operation_setting.ModelSquareSetting{SortMode: "usage", SortMetric: "requests", SortDays: 7}
	common.DataExportEnabled = true
	encoded, err := common.Marshal(BuildModelSquareOrder(pricing))
	require.NoError(t, err)
	assert.JSONEq(t, `{"recommended":["beta","Kappa","gamma","delta"],"requests":["beta","Kappa","gamma","delta"],"tokens":["Kappa","gamma","beta"]}`, string(encoded))
}

func TestRankingsHistoricalVendors(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	previousDB := model.DB
	model.DB = db
	model.InvalidatePricingCache()
	t.Cleanup(func() {
		model.InvalidatePricingCache()
		model.DB = previousDB
		require.NoError(t, conn.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.QuotaData{}, &model.Vendor{}, &model.Model{}, &model.Channel{}, &model.Ability{}))
	vendor := model.Vendor{Name: "Acme", Icon: "Acme.Color"}
	require.NoError(t, db.Create(&vendor).Error)
	hidden := model.Model{ModelName: "gpt-hidden", VendorID: vendor.Id}
	require.NoError(t, db.Create(&hidden).Error)
	require.NoError(t, db.Model(&hidden).Update("status", 0).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: "archive-", NameRule: model.NameRulePrefix, VendorID: vendor.Id}).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: "archive-gpt-unassigned"}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Model: hidden.ModelName, Group: "default", ChannelId: 1, Enabled: true},
		{Model: "gemini-live", Group: "default", ChannelId: 1, Enabled: true},
	}).Error)

	now := time.Unix(1750000000, 0)
	hourAgo := now.Add(-time.Hour).Unix()
	require.NoError(t, db.Create(&[]model.QuotaData{
		{ModelName: hidden.ModelName, CreatedAt: hourAgo, TokenUsed: 70},
		{ModelName: "gemini-retired", CreatedAt: hourAgo, TokenUsed: 60},
		{ModelName: "gemini-live", CreatedAt: hourAgo, TokenUsed: 40},
		{ModelName: "archive-gemini", CreatedAt: hourAgo, TokenUsed: 20},
		{ModelName: "unmapped", CreatedAt: hourAgo, TokenUsed: 10},
		{ModelName: "claude-retired", CreatedAt: hourAgo, TokenUsed: 5},
		{ModelName: "archive-gpt-unassigned", CreatedAt: hourAgo, TokenUsed: 3},
		{ModelName: "gemini-previous", CreatedAt: now.Add(-8 * 24 * time.Hour).Unix(), TokenUsed: 80},
	}).Error)
	config, err := rankingConfig("week")
	require.NoError(t, err)
	data, err := buildRankingsSnapshot(config, now)
	require.NoError(t, err)
	require.Len(t, data.Models, 7)
	assert.Equal(t, "Acme", data.Models[0].Vendor)
	assert.Equal(t, "Acme.Color", data.Models[0].VendorIcon)
	assert.Equal(t, "Google", data.Models[1].Vendor)
	assert.Equal(t, "Gemini.Color", data.Models[1].VendorIcon)
	assert.Equal(t, "Acme", data.Models[3].Vendor)
	assert.Equal(t, "Unknown", data.Models[4].Vendor)
	assert.Equal(t, "Anthropic", data.Models[5].Vendor)
	assert.Equal(t, "Unknown", data.Models[6].Vendor, "显式空归属优先于前缀和默认规则")
	require.NotEmpty(t, data.Vendors)
	assert.Equal(t, "Google", data.Vendors[0].Vendor)
	assert.Equal(t, int64(100), data.Vendors[0].TotalTokens)
	assert.Equal(t, 25.0, data.Vendors[0].GrowthPct)
	require.NotEmpty(t, data.VendorShareHistory.Points)
	assert.Equal(t, "Google", data.VendorShareHistory.Points[0].Vendor)
	assert.Equal(t, int64(100), data.VendorShareHistory.Points[0].Tokens)

	// 历史归属不能让隐藏模型或仅在历史中出现的默认供应商进入公开目录。
	catalog := model.GetPricingSnapshot()
	require.Len(t, catalog.Pricing, 1)
	assert.Equal(t, "gemini-live", catalog.Pricing[0].ModelName)
	var publicVendors []string
	for _, v := range catalog.Vendors {
		publicVendors = append(publicVendors, v.Name)
	}
	assert.ElementsMatch(t, []string{"Acme", "Google"}, publicVendors)

	// 刷新后的归属只对新快照生效。
	require.NoError(t, db.Model(&hidden).Update("vendor_id", 0).Error)
	model.InvalidatePricingCache()
	names := []string{hidden.ModelName}
	assert.NotContains(t, model.GetPricingSnapshot().ResolveModelVendors(names), hidden.ModelName)
	assert.Equal(t, "Acme", catalog.ResolveModelVendors(names)[hidden.ModelName].Name)
}
