package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func useFrontendOptionMigrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB := DB
	previousType := common.MainDatabaseType()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Option{}))
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousType)
	})
	return db
}

func requireOptionValue(t *testing.T, db *gorm.DB, key string) string {
	t.Helper()
	var option Option
	require.NoError(t, db.Where(&Option{Key: key}).First(&option).Error)
	return option.Value
}

func requireOptionMissing(t *testing.T, db *gorm.DB, key string) {
	t.Helper()
	var option Option
	assert.ErrorIs(t, db.Where(&Option{Key: key}).First(&option).Error, gorm.ErrRecordNotFound)
}

func TestMigrateRetiredFrontendOptionsMigratesValidValuesIdempotently(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	legacy := []Option{
		{Key: retiredThemeOptionKey, Value: "classic"},
		{Key: "ApiInfo", Value: `[{"url":"https://api.example.com","route":"primary","description":"API","color":"blue"}]`},
		{Key: "Announcements", Value: `[{"content":"maintenance","publishDate":"2026-07-20T00:00:00Z","type":"warning"}]`},
		{Key: "FAQ", Value: `[{"title":"Question","content":"Answer"}]`},
	}
	require.NoError(t, db.Create(&legacy).Error)

	require.NoError(t, MigrateRetiredFrontendOptions())
	assert.Equal(t, "default", requireOptionValue(t, db, retiredThemeOptionKey))
	assert.JSONEq(t, legacy[1].Value, requireOptionValue(t, db, "console_setting.api_info"))
	assert.Equal(t, legacy[2].Value, requireOptionValue(t, db, "console_setting.announcements"))
	assert.JSONEq(t, `[{"question":"Question","answer":"Answer"}]`, requireOptionValue(t, db, "console_setting.faq"))
	for _, key := range []string{"ApiInfo", "Announcements", "FAQ"} {
		requireOptionMissing(t, db, key)
	}

	before, err := AllOption()
	require.NoError(t, err)
	require.NoError(t, MigrateRetiredFrontendOptions())
	after, err := AllOption()
	require.NoError(t, err)
	assert.ElementsMatch(t, before, after)
}

func TestLegacyConsoleListMigrationCapsAPIInfoAndFAQ(t *testing.T) {
	apiInfo := make([]map[string]any, 51)
	faq := make([]map[string]any, 51)
	for i := range apiInfo {
		apiInfo[i] = map[string]any{
			"url":         fmt.Sprintf("https://api-%d.example.com", i),
			"route":       fmt.Sprintf("route-%d", i),
			"description": "API",
			"color":       "blue",
		}
		faq[i] = map[string]any{"title": fmt.Sprintf("Question %d", i), "content": "Answer"}
	}
	apiBytes, err := common.Marshal(apiInfo)
	require.NoError(t, err)
	faqBytes, err := common.Marshal(faq)
	require.NoError(t, err)

	migratedAPI, err := transformLegacyAPIInfo(string(apiBytes))
	require.NoError(t, err)
	migratedFAQ, err := transformLegacyFAQ(string(faqBytes))
	require.NoError(t, err)
	var apiResult []map[string]any
	require.NoError(t, common.UnmarshalJsonStr(migratedAPI, &apiResult))
	var faqResult []map[string]any
	require.NoError(t, common.UnmarshalJsonStr(migratedFAQ, &faqResult))
	assert.Len(t, apiResult, 50)
	assert.Len(t, faqResult, 50)
}

func TestMigrateRetiredFrontendOptionsPreservesMalformedValuesAndContinues(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	legacy := []Option{
		{Key: "ApiInfo", Value: `{invalid`},
		{Key: "FAQ", Value: `[{"question":"Question","answer":"Answer"}]`},
	}
	require.NoError(t, db.Create(&legacy).Error)

	require.NoError(t, MigrateRetiredFrontendOptions())
	assert.Equal(t, `{invalid`, requireOptionValue(t, db, "ApiInfo"))
	requireOptionMissing(t, db, "console_setting.api_info")
	requireOptionMissing(t, db, "FAQ")
	assert.JSONEq(t, legacy[1].Value, requireOptionValue(t, db, "console_setting.faq"))
}

func TestMigrateRetiredFrontendOptionsPreservesMixedInvalidFAQ(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	legacyFAQ := `[{"question":"Valid question","answer":"Valid answer"},{"question":"Missing answer"}]`
	require.NoError(t, db.Create(&Option{Key: "FAQ", Value: legacyFAQ}).Error)

	require.NoError(t, MigrateRetiredFrontendOptions())
	assert.Equal(t, legacyFAQ, requireOptionValue(t, db, "FAQ"))
	requireOptionMissing(t, db, "console_setting.faq")
}

func TestMigrateRetiredFrontendOptionsKeepsAuthoritativeTargets(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	options := []Option{
		{Key: "ApiInfo", Value: `{invalid`},
		{Key: "console_setting.api_info", Value: `[{"url":"https://new.example.com"}]`},
	}
	require.NoError(t, db.Create(&options).Error)

	require.NoError(t, MigrateRetiredFrontendOptions())
	assert.Equal(t, options[1].Value, requireOptionValue(t, db, "console_setting.api_info"))
	requireOptionMissing(t, db, "ApiInfo")
}

func TestMigrateRetiredFrontendOptionsKeepsEmptyAuthoritativeTargets(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	options := []Option{
		{Key: "ApiInfo", Value: `[{"url":"https://old.example.com"}]`},
		{Key: "console_setting.api_info", Value: ""},
	}
	require.NoError(t, db.Create(&options).Error)

	require.NoError(t, MigrateRetiredFrontendOptions())
	assert.Empty(t, requireOptionValue(t, db, "console_setting.api_info"))
	requireOptionMissing(t, db, "ApiInfo")
}

func TestRetiredConsoleFeaturesDatabase(t *testing.T) {
	// 复现 v1.0.0-rc.53 的签到记录和唯一索引，升级不得改写历史奖励。
	type Checkin struct {
		Id           int    `gorm:"primaryKey;autoIncrement"`
		UserId       int    `gorm:"not null;uniqueIndex:idx_user_checkin_date"`
		CheckinDate  string `gorm:"type:varchar(10);not null;uniqueIndex:idx_user_checkin_date"`
		QuotaAwarded int    `gorm:"not null"`
		CreatedAt    int64  `gorm:"bigint"`
	}
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, upgrade := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/upgrade=%t", dialect, upgrade), func(t *testing.T) {
				db := useMaintenanceDatabase(t, dialect)
				award := Checkin{UserId: 42, CheckinDate: "2026-01-02", QuotaAwarded: 1200}
				options := []Option{
					{Key: "UptimeKumaUrl", Value: "https://status.example.com"},
					{Key: "UptimeKumaSlug", Value: "status"},
					{Key: "console_setting.uptime_kuma_enabled", Value: "true"},
					{Key: "Chats", Value: "[]"},
					{Key: "checkin_setting.enabled", Value: "true"},
					{Key: "WorkerUrl", Value: "https://worker.example.com"},
					{Key: "WorkerValidKey", Value: "legacy"},
					{Key: "WorkerAllowHttpImageRequestEnabled", Value: "true"},
					{Key: "TurnstileCheckEnabled", Value: "true"},
					{Key: "TurnstileSiteKey", Value: "legacy"},
					{Key: "TurnstileSecretKey", Value: "legacy"},
					{Key: "model_deployment.ionet.enabled", Value: "true"},
					{Key: "model_deployment.ionet.api_key", Value: "legacy"},
				}
				if upgrade {
					require.NoError(t, db.AutoMigrate(&Checkin{}, &Option{}, &User{}))
					require.NoError(t, db.Create(&award).Error)
					require.NoError(t, db.Create(&User{Id: award.UserId, Username: "legacy", Quota: award.QuotaAwarded}).Error)
					require.NoError(t, db.Create(&options).Error)
				}
				for range 2 {
					require.NoError(t, migrateDB())
					require.NoError(t, MigrateRetiredFrontendOptions())
				}
				assert.Equal(t, upgrade, db.Migrator().HasTable("checkins"))
				if !upgrade {
					return
				}
				var record Checkin
				require.NoError(t, db.First(&record, award.Id).Error)
				assert.Equal(t, award, record)
				assert.True(t, db.Migrator().HasIndex(&Checkin{}, "idx_user_checkin_date"))
				quota, err := GetUserQuota(award.UserId, false)
				require.NoError(t, err)
				assert.Equal(t, award.QuotaAwarded, quota)
				require.NoError(t, LoadOptionsFromDatabase())
				for _, option := range options {
					assert.NotContains(t, common.OptionMap, option.Key)
					assert.Error(t, UpdateOption(option.Key, "updated"), option.Key)
					assert.Equal(t, option.Value, requireOptionValue(t, db, option.Key))
				}
				assert.Error(t, UpdateOptionsBulk(map[string]string{"console_setting.uptime_kuma_groups": "[]"}))
				requireOptionMissing(t, db, "console_setting.uptime_kuma_groups")
			})
		}
	}
}

func TestRetiredThemeOptionIsPersistedButNotPublished(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	previousMap := common.OptionMap
	t.Cleanup(func() { common.OptionMap = previousMap })
	common.OptionMap = map[string]string{}

	require.NoError(t, UpdateOption(retiredThemeOptionKey, "default"))
	assert.Equal(t, "default", requireOptionValue(t, db, retiredThemeOptionKey))
	_, published := common.OptionMap[retiredThemeOptionKey]
	assert.False(t, published)
}

func TestRetiredPaymentOptionsAreNotLoadedOrWritable(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	common.OptionMapRWMutex.Lock()
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptionMap
		common.OptionMapRWMutex.Unlock()
	})
	retired := []Option{
		{Key: "StripeApiSecret", Value: "sk_live_secret"},
		{Key: "WaffoPrivateKey", Value: "private"},
		{Key: "EpayKey", Value: "epay"},
		{Key: "PayMethods", Value: `[]`},
		{Key: "payment_setting.compliance_confirmed", Value: "true"},
	}
	require.NoError(t, db.Create(&retired).Error)
	require.NoError(t, db.Create(&Option{Key: "USDExchangeRate", Value: "7.1"}).Error)

	require.NoError(t, LoadOptionsFromDatabase())
	common.OptionMapRWMutex.RLock()
	for _, option := range retired {
		_, loaded := common.OptionMap[option.Key]
		assert.False(t, loaded, option.Key)
	}
	assert.Equal(t, "7.1", common.OptionMap["USDExchangeRate"])
	common.OptionMapRWMutex.RUnlock()

	for _, option := range retired {
		assert.ErrorIs(t, validateOptionValue(option.Key, "x"), errRetiredPaymentOption, option.Key)
	}
	for _, key := range []string{"Price", "USDExchangeRate", "QuotaForInviter"} {
		assert.False(t, isRetiredPaymentOptionKey(key), key)
	}
}
